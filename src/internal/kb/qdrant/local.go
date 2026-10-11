package qdrant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/kb"
	"github.com/mowen/mowen-go/src/internal/subproc"
)

// Local kb.Local 的实现类：管一份**装在这台机器上**的 Qdrant（<数据根>/qdrant/qdrant.exe）。
//
// 为什么这块要有个进程管理器：知识库的整条链在「Qdrant 没起」这一态上的表现，历来是一串
// 连接错误堆栈（见 rest.go 里 probe 那句注释），而唯一能把它变成一句人话的，是已经在跑、
// 且知道那个 exe 落在哪里的这个进程。浏览器自己起不了本机程序，画布节点更不该顺手起一个
// ——所以入口长成一张面板、动作只有用户显式按下才发生（与开机自启那条同一套纪律）。
//
// 三条口径是这块的本体，改代码前先读：
//  1. **Stop 只停自己起的；StopAny（面板那枚「停止」）认准了才代停**。判「是不是我的」用的是
//     手里那个进程句柄还活着；不是自己的那一份，StopAny 先 netstat 反查在听 PID、再用 tasklist
//     认映像名——是 qdrant 才动手（2026-10-11 用户裁定：面板按下去要真的停），认不出/不是 qdrant
//     如实拒绝。停机判据用「端口不再应答」而不是进程表；盲杀一个不是我们的进程，代价是用户别的
//     程序没了，所以映像名这道闸一个字都不能松。退出路径（Service.Close）走的是 Stop：
//     关程序绝不顺手带走用户自己起的库。
//  2. **端口上已经有人应答时绝不拉起第二个**。本机量过：一份 0.0.0.0:6333 在听时，第二个实例
//     仍能把 127.0.0.1:6333 抢走并盖住真库（它不报地址冲突）。所以在 exec 之前先做一次 TCP
//     探测，宁可回一句「已经有人在应答」。
//  3. **孩子跟着父亲走**。kb.Service.Close() 会调 Stop，退出路径不留一个没人知道的监听者；
//     从没打开过面板的进程连这条链都不会构造（Service.Local() 是懒的）。
type Local struct {
	cfg kb.Config
	dir string // <DataRoot>/qdrant
	r   *rest

	// newProc 是「把进程拉起来」那一步的接缝，测试拿它换掉一个真 86MB 的 exe。
	// 换掉的只有这一格：前面那三条款径与后面的等就绪、端口复查全都照跑。
	newProc func(exe, dir string, logFile *os.File) procHandle

	// StopAny 代停外部实例的三步接缝：netstat 反查在听 PID、tasklist 认映像名、taskkill 动手。
	// 测试换掉它们来钉「映像名闸」——真去进程表里找一个名叫 qdrant.exe 的替身是做不到的，
	// 而判据本身（认不准就不动手）必须照跑。
	listenPids func(hostPort string) ([]int, error)
	procImage  func(pid int) (string, error)
	killTree   func(pid int) error

	mu        sync.Mutex
	proc      procHandle
	done      chan struct{} // 子进程 Wait 回来后关闭
	exitWhy   string        // 我们起的那一个自己退了的原因（空＝没退过）
	startedAt time.Time
}

// procHandle 一个本机进程的最小面：起、报 pid、杀、等它结束。
//
// 抽成接口不是为了换实现，是为了让「起来了就退」「杀完端口还在应答」这两种只在真进程上
// 才出现的形状，能在不带真进程的用例里被读到。
type procHandle interface {
	Start() error
	Pid() int
	Kill() error
	Wait() error
}

// osProc procHandle 的生产实现（真的那个孩子）。
type osProc struct{ cmd *exec.Cmd }

func (p *osProc) Start() error { return p.cmd.Start() }

func (p *osProc) Pid() int {
	if p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *osProc) Kill() error { return p.cmd.Process.Kill() }

func (p *osProc) Wait() error { return p.cmd.Wait() }

const (
	// localSubdir 数据根下那一份本机部署的目录名。与 docs 里教的那条 `cd .mowen/qdrant` 同源，
	// 也是 config / storage / .qdrant-initialized 实际躺着的那个目录。
	localSubdir = "qdrant"
	// localLogFile 子进程输出的落点。Qdrant 自己就写这个文件名，沿用它的形状。
	localLogFile = "qdrant.log"
	// startPoll 等就绪/等端口关掉的探测间隔。
	startPoll = 300 * time.Millisecond
	// startWait 拉起后最多等多久。本机量过冷启动约 1s；留 20s 是给已有整库要重放的场合
	//（那时候用户看得见的是「正在启动」，不是永远转圈）。
	startWait = 20 * time.Second
	// portGoneWait 杀掉之后等多久让端口真的不再应答。
	portGoneWait = 3 * time.Second
	// dialTimeout 端口占用那一次 TCP 探测的预算：本机回环，给到 1s 已经是宽。
	dialTimeout = time.Second
)

// NewLocal 构造本机进程管理器（由 init 注册进 kb 的构造器注册表）。
//
// 地址非法时**不**返回 nil：nil 会被核心层当成「这个构造器没有候选」而静默跳过，
// 用户拿到的是「没有注册过实现类」那句与真因无关的话。这里照样造一份，
// 并把 newRest 那句人话留在 rest.badURL 上——Status 每次先问它，
// 于是那句「应形如 http://127.0.0.1:6333」真的从面板出去，而不是被一句 stdlib 的 parse 错顶掉。
func NewLocal(c kb.Config) kb.Local {
	dir := filepath.Join(c.DataRoot, localSubdir)
	r, err := newRest(c.QdrantBaseURL, c.QdrantAPIKey)
	if err != nil {
		r = &rest{base: strings.TrimSpace(c.QdrantBaseURL), client: offlineClient(), badURL: err.Error()}
	}
	l := &Local{cfg: c, dir: dir, r: r}
	l.newProc = l.defaultProc
	l.listenPids = listeningPidsOn
	l.procImage = processImageNameOf
	l.killTree = killProcessTree
	return l
}

func init() { kb.RegisterLocalCtor(NewLocal) }

// offlineClient 给「地址本身就配错了」那一条路一份永远失败的客户端。
//
// 为什么不能留 nil：这一份 rest 同时被 Status 与 Start 拿着，check 那一路现在有 badURL 挡着，
// 但任何一个后来加上的读取（集合详情就是第二个）都会踩到 nil 而 panic。
// 构造期把客户端配上，等于让「配置写错」这条路上不存在 panic 这个分支——
// 而那条路用户随手就能走到（把 ai.kb.qdrantBaseUrl 写成 127.0.0.1:6333，少个 http://）。
func offlineClient() *http.Client { return &http.Client{Timeout: dialTimeout} }

// ExePath 本机程序路径。非 Windows 上不带 .exe：那份部署在别的系统上是解压出来的同名文件。
func (l *Local) ExePath() string {
	name := localSubdir
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(l.dir, name)
}

func (l *Local) logPath() string { return filepath.Join(l.dir, localLogFile) }

func (l *Local) defaultProc(exe, dir string, logFile *os.File) procHandle {
	cmd := exec.Command(exe)
	subproc.NoConsole(cmd) // 交付出去的 exe 是 GUI 子系统：孩子没有控制台可继承，也别新建一张
	cmd.Dir = dir
	// 三路标准流全部给定：留 nil 是「继承父进程」，而这个进程在交付形态下名下什么都没有，
	// 继承来的句柄会让子进程第一次写日志就自己撞死。更糟的是孙子握着同一根管道写端，
	// 于是父侧的 Wait 永远回不来——#91 那一族的成因。
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, logFile, logFile
	return &osProc{cmd: cmd}
}

// Owned 报告应答这个地址的那一个是不是本进程拉起的。
func (l *Local) Owned() (int, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.runningLocked() {
		return 0, false
	}
	return l.proc.Pid(), true
}

// runningLocked 手里那个孩子是否还在跑。调用方持锁。
//
// 判据是 done 通道而不是 ProcessState：Wait 没回来之前 ProcessState 恒为 nil，
// 拿它当「还在跑」会把一个刚死掉、还没被收的进程也判成活着——那正是 Stop 要幂等的那一态。
func (l *Local) runningLocked() bool {
	if l.proc == nil {
		return false
	}
	select {
	case <-l.done:
		return false
	default:
		return true
	}
}

// Status 现读一份状态。永不返回 error：这一格的全部坏消息都以字段的形式说话，
// 让 handler 不必为了「探测失败」再写一套分支（reason 就是那条分支）。
func (l *Local) Status(ctx context.Context) (kb.LocalReading, error) {
	out := kb.LocalReading{BaseURL: l.cfg.QdrantBaseURL, ExePath: l.ExePath()}
	if fi, err := os.Stat(out.ExePath); err == nil && !fi.IsDir() {
		out.ExePresent = true
	}
	l.mu.Lock()
	out.Owned = l.runningLocked()
	if out.Owned {
		out.Pid = l.proc.Pid()
		out.StartedAtMs = l.startedAt.UnixMilli()
	}
	out.ExitReason = l.exitWhy
	l.mu.Unlock()

	ok, why := l.r.check(ctx)
	out.Reachable = ok
	out.Reason = why
	if !ok {
		// 没在跑的时候，「程序在不在盘上」是用户下一句要问的：并进同一句话里，省得面板再拼第二遍
		//（两处各写一遍就会出现「面板说没装、启动按钮却说已经有人在应答」）。
		if !out.ExePresent {
			out.Reason += "；本机程序也不在：" + out.ExePath
		}
		return out, nil
	}
	// 根信息只用来认「应答的确实是 Qdrant、是哪一版」。这一步失败不影响 reachable：
	// 端口上是个别的东西时，那句错误原文比一个空的版本号有用得多。
	var root struct {
		Version string `json:"version"`
	}
	if err := l.r.getOnce(ctx, "/", &root); err != nil {
		out.Reason = "地址有人应答，但读不出服务端信息：" + err.Error()
	} else {
		out.Version = root.Version
	}
	cols, err := l.listCollections(ctx)
	if err != nil {
		out.Reason = "集合清单读取失败：" + err.Error()
		return out, nil
	}
	out.Collections = cols
	return out, nil
}

// listCollections 先列名字，再逐个取点数与维度。
//
// 为什么要第二趟：`GET /collections` 只回 name+status，点数与维度在 `GET /collections/{name}`
// 里。本机这个库通常只有个位数集合，N+1 次回环请求比在界面上写一句「点数要点开才看得见」便宜。
func (l *Local) listCollections(ctx context.Context) ([]kb.CollectionInfo, error) {
	var resp struct {
		Result struct {
			Collections []struct {
				Name   string `json:"name"`
				Status string `json:"status"`
			} `json:"collections"`
		} `json:"result"`
	}
	if err := l.r.getOnce(ctx, "/collections", &resp); err != nil {
		return nil, err
	}
	active := strings.TrimSpace(l.cfg.Collection)
	out := make([]kb.CollectionInfo, 0, len(resp.Result.Collections))
	for _, c := range resp.Result.Collections {
		info := kb.CollectionInfo{Name: c.Name, Status: c.Status, Active: c.Name == active && active != ""}
		// 单个集合读不出（被并发删了、或这份服务端的回包形状不是认的那一种）时**保留这一行**，
		// 只把点数留 0：整张表因为一行读不出来就消失，用户分不清「库里没集合」和「集合名有但取不到」。
		if detail, err := l.collectionDetail(ctx, c.Name); err == nil {
			info.PointsCount = detail.points
			info.VectorSize = detail.dim
			if detail.status != "" {
				info.Status = detail.status
			}
		}
		out = append(out, info)
	}
	return out, nil
}

type collectionDetail struct {
	points int
	dim    int
	status string
}

// collectionDetail 取一个集合的点数与维度。
//
// 维度那一路径是 result.config.params.vectors.size —— store.go 里已经为它栽过一次
// （少写一层 config 时 json 解析不报错、维度安静地留零值，于是任何已存在的集合都被判成 0 维）。
// 同一个形状第二次读，就把那条实测结论一起带过来，别照着 Qdrant 别的版本文档改。
func (l *Local) collectionDetail(ctx context.Context, name string) (collectionDetail, error) {
	var d collectionDetail
	if strings.TrimSpace(name) == "" {
		return d, errors.New("集合名为空")
	}
	// 名字来自服务端自己的清单，但路径仍是拼出来的：含 '/'、'?' 的名字会把这一发打到别处去
	//（与 Store.collectionPath 同一道防线，同一句理由）。
	if strings.ContainsAny(name, "/?#& \t") {
		return d, fmt.Errorf("向量库集合名含非法字符: %q", name)
	}
	var resp struct {
		Result struct {
			Status      string `json:"status"`
			PointsCount int    `json:"points_count"`
			Config      struct {
				Params struct {
					Vectors struct {
						Size int `json:"size"`
					} `json:"vectors"`
				} `json:"params"`
			} `json:"config"`
		} `json:"result"`
	}
	if err := l.r.getOnce(ctx, "/collections/"+name, &resp); err != nil {
		return d, err
	}
	return collectionDetail{
		points: resp.Result.PointsCount,
		dim:    resp.Result.Config.Params.Vectors.Size,
		status: resp.Result.Status,
	}, nil
}

// DeleteCollection 删一个集合并返回动作之后的读数。
//
// 两道闸都住在这：① 名字非法（空 / 含 / ? # & 空格制表）直接拒——名字来自界面，但
// DELETE /collections/{name} 是拼出来的，含这些字符会把这一发打到别处去（与 collectionDetail 同防线）。
// ② **正在被知识库用的那一个不许删**（name == ai.kb.collection）：那会直接打掉在线检索的向量库，
// 用户想清「未使用」却把在用的也删了，比误删更糟。这是后端硬闸，前端即便漏画那枚钮也不会放过去。
// 404 当作已删除：清理场景里「已经不在了」是目标态，不是错误。
func (l *Local) DeleteCollection(ctx context.Context, name string) (kb.LocalReading, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("集合名为空")
	}
	active := strings.TrimSpace(l.cfg.Collection)
	if name == active && active != "" {
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("集合 %q 是知识库当前在用的，不能删除（它仍被本节点检索）", name)
	}
	if strings.ContainsAny(name, "/?#& \t") {
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("向量库集合名含非法字符: %q", name)
	}
	code, _, err := l.r.delete(ctx, "/collections/"+name)
	if err != nil {
		// 404 = 已经不在：清理场景把「已删」当成功，不报错。
		if code == http.StatusNotFound {
			st, _ := l.Status(ctx)
			return st, nil
		}
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("删除集合 %q 失败：%v", name, err)
	}
	st, _ := l.Status(ctx)
	return st, nil
}

// scrollBatch / maxScrollScan 一次 scroll 翻页的批量与整个读取过程的扫描上限。
// 上限是给「q 过滤」那一路的兜底：匹配稀疏时不能为凑满 limit 把一个百万点的库
// 翻进一次 HTTP 请求里——扫到顶就带着已凑到的（可能不足 limit）如实返回。
const (
	scrollBatch   = 128
	maxScrollScan = 2048
	// sampleTextMax 单条样例正文的截断长度：样例是「看一眼库里灌了什么」，不是全文阅读器。
	sampleTextMax = 400
)

// ScrollPoints 取一个集合里前 limit 条向量点样例（库信息格「点集合名」那一入口的读口）。
//
// 走 Qdrant 的 /points/scroll（带 payload、不带向量）：样例只要人看得懂的那几格。
// q 非空时按块正文/篇名/文档 id 的子串过滤（大小写不敏感）——Qdrant 的 scroll 只认结构化
// filter，文本子串这种「人话过滤」只能在这一侧边翻边挑，上限兜底见 maxScrollScan。
// 每页一次、不带重试（attempts=1）：与 Status 那族同一口径，管理面要的是立刻如实，
// 扛启动竞态的重试是写路径（入库/召回）的事。
func (l *Local) ScrollPoints(ctx context.Context, collection, q string, limit int) ([]kb.PointSample, error) {
	if l.r.badURL != "" {
		return nil, fmt.Errorf("%s", l.r.badURL)
	}
	name := strings.TrimSpace(collection)
	if name == "" {
		return nil, fmt.Errorf("集合名为空")
	}
	if strings.ContainsAny(name, "/?#& \t") {
		return nil, fmt.Errorf("向量库集合名含非法字符: %q", name)
	}
	if limit <= 0 {
		limit = 5
	}
	if limit > 50 {
		limit = 50
	}
	needle := strings.ToLower(strings.TrimSpace(q))

	var out []kb.PointSample
	var offset any // scroll 的翻页游标（next_page_offset 原样传回；json 反解出的数字/字符串都接得住）
	scanned := 0
	for len(out) < limit && scanned < maxScrollScan {
		req := map[string]any{"limit": scrollBatch, "with_payload": true}
		if offset != nil {
			req["offset"] = offset
		}
		raw, err := json.Marshal(req)
		if err != nil {
			return nil, fmt.Errorf("向量库请求体编码失败: %w", err)
		}
		code, body, err := l.r.do(ctx, http.MethodPost,
			"/collections/"+url.PathEscape(name)+"/points/scroll", raw, 1)
		if err != nil {
			if isConnErr(err) {
				return nil, fmt.Errorf("连不上向量库（%s）：先把 Qdrant 启动起来（知识库管理面板的「库信息」页有一枚启动钮）", l.cfg.QdrantBaseURL)
			}
			return nil, err
		}
		if code == http.StatusNotFound {
			return nil, fmt.Errorf("集合 %q 不存在——可能刚被删掉，回上一页点「刷新」再看", name)
		}
		if code != http.StatusOK {
			return nil, statusErr(http.MethodPost, "/points/scroll", code, body)
		}
		var page struct {
			Result struct {
				Points []struct {
					ID      any         `json:"id"`
					Payload kb.Payload  `json:"payload"`
				} `json:"points"`
				Next any `json:"next_page_offset"`
			} `json:"result"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("向量库应答不是认得的形状（/points/scroll）：%v", err)
		}
		if len(page.Result.Points) == 0 {
			break
		}
		for _, p := range page.Result.Points {
			if matchSample(p.Payload, needle) {
				out = append(out, kb.PointSample{
					ID:         fmt.Sprintf("%v", p.ID),
					SourceName: p.Payload.SourceName,
					ChunkIdx:   p.Payload.ChunkIdx,
					Text:       truncateSample(p.Payload.Text),
					Media:      p.Payload.Media,
				})
				if len(out) >= limit {
					break
				}
			}
		}
		scanned += len(page.Result.Points)
		offset = page.Result.Next
		if offset == nil {
			break
		}
	}
	return out, nil
}

// matchSample 一条点要不要进样例清单：q 为空全要；非空时对块正文/篇名/文档 id 做
// 大小写不敏感的子串匹配（Media 标记也一并放开，搜「video」能搜到视频段）。
func matchSample(p kb.Payload, needle string) bool {
	if needle == "" {
		return true
	}
	hay := strings.ToLower(p.Text + "\n" + p.SourceName + "\n" + p.DocID + "\n" + p.Media)
	return strings.Contains(hay, needle)
}

// truncateSample 单条样例正文的截断，按 rune 数不按字节——中文断在半个字上比截断本身更难看。
func truncateSample(s string) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= sampleTextMax {
		return string(r)
	}
	return string(r[:sampleTextMax]) + "…"
}

// Start 拉起本机程序并等它就绪。
func (l *Local) Start(ctx context.Context) (kb.LocalReading, error) {
	l.mu.Lock()
	if l.runningLocked() {
		pid := l.proc.Pid()
		l.mu.Unlock()
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("Qdrant 已由本程序启动（PID %d），无需再启一次", pid)
	}
	exe := l.ExePath()
	if fi, err := os.Stat(exe); err != nil || fi.IsDir() {
		l.mu.Unlock()
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("找不到本机 Qdrant 程序：%s ——安装方式见 docs/knowledge-base-embeddinggemma-qdrant.md", exe)
	}
	if open, hostPort := l.portOpen(); open {
		l.mu.Unlock()
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("%s 上已经有进程在监听（不是本程序起的）——不再拉起第二个。本机实测：一份在听的实例挡不住"+
			"第二个实例把回环地址抢走，抢走的那个会盖住真库。要换掉它，请回到启动它的那个终端里把它停掉", hostPort)
	}
	logFile, err := os.OpenFile(l.logPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		l.mu.Unlock()
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("打不开 Qdrant 的日志文件 %s：%v", l.logPath(), err)
	}
	proc := l.newProc(exe, l.dir, logFile)
	// 父侧这份句柄立刻关掉：孩子拿到的是它自己那一份复制，留着只会让我们多握一根 fd。
	_ = logFile.Close()
	startErr := proc.Start()
	if startErr == nil {
		done := make(chan struct{})
		l.proc, l.done, l.startedAt, l.exitWhy = proc, done, time.Now(), ""
		l.mu.Unlock()
		go func() {
			err := proc.Wait()
			why := ""
			if err != nil {
				why = err.Error()
			}
			l.mu.Lock()
			l.exitWhy = why
			l.mu.Unlock()
			close(done)
		}()
	} else {
		l.mu.Unlock()
	}
	if startErr != nil {
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("拉起 %s 失败：%v（启动日志见 %s）", exe, startErr, l.logPath())
	}
	// Wait 必须有人收：没人收的孩子退出后会变成僵尸（在本机上表现为进程表里那一行永远在），
	// 而下一句「它是不是自己退了了的」判据也全靠这个通道。
	if err := l.waitReady(ctx); err != nil {
		// 失败时的读数**重读一次**，别回等就绪之前那一眼：waitReady 只有在亲眼看见孩子退了
		// 之后才报这句错，手上那份旧快照却还写着「运行中 PID x」——于是面板同一屏出现
		// 「启动失败：起来就退出了」和一枚亮着的运行状态，那正是这块要消灭的东西。
		st, _ := l.Status(ctx)
		return st, err
	}
	return l.Status(ctx)
}

// waitReady 在 startWait 里反复探 /readyz。
//
// 中途发现孩子已经退了要**立刻**停等：否则一个「起来就报配置错误退出」的实例（config.yaml 被
// 改坏就是这个形状）会让面板转满 20 秒，最后只给出一句「没就绪」。
func (l *Local) waitReady(ctx context.Context) error {
	deadline := time.Now().Add(startWait)
	var lastWhy string
	for {
		ok, why := l.r.check(ctx)
		if ok {
			return nil
		}
		lastWhy = why
		l.mu.Lock()
		gone, exitWhy := !l.runningLocked(), l.exitWhy
		l.mu.Unlock()
		if gone {
			return fmt.Errorf("Qdrant 起来就退出了（%s），启动日志见 %s", orDefault(exitWhy, "进程已结束"), l.logPath())
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("已拉起 Qdrant，但 %s 内 /readyz 仍未应答：%s（启动日志见 %s）", startWait, lastWhy, l.logPath())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(startPoll):
		}
	}
}

// Stop 收掉本程序拉起的那一个；不是我们起的时候静默不动。退出路径（Service.Close）专用：
// 关程序绝不带走用户自己起的库——面板那枚「停止」走的是 StopAny，别把两条纪律混进同一个动词。
func (l *Local) Stop(ctx context.Context) (kb.LocalReading, error) {
	l.mu.Lock()
	proc, done := l.proc, l.done
	running := l.runningLocked()
	l.mu.Unlock()
	if !running {
		return l.Status(ctx)
	}
	return l.stopOwned(ctx, proc, done)
}

// stopOwned 收掉手里句柄指着的那个孩子（Stop 与 StopAny 共用的一段）。
//
// Kill 而不是优雅关闭：Windows 上对一个 GUI 子系统的进程没有可控的 WM_CLOSE 通道，
// 而 Qdrant 的写入走 WAL + wait=true，被结束之后的恢复是它自己的职责。
// 代价如实写在面板上（「停止会直接结束进程」），不假装那是一次干净的关库。
func (l *Local) stopOwned(ctx context.Context, proc procHandle, done chan struct{}) (kb.LocalReading, error) {
	if err := proc.Kill(); err != nil {
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("结束 Qdrant（PID %d）失败：%v", proc.Pid(), err)
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
	if !l.waitForPortGone(ctx) {
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("已结束 PID %d，但那个端口还在应答——可能还有第二个实例在跑", proc.Pid())
	}
	l.mu.Lock()
	l.proc = nil
	l.mu.Unlock()
	return l.Status(ctx)
}

// StopAny 面板那枚「停止」（2026-10-11 用户裁定：按下去就要真的停）。
//
// 手里有活孩子就走 stopOwned；没有而端口上仍有人应答，就代停——但认准了才动手：
// netstat 反查在听 PID、tasklist 认映像名，是 Qdrant 才 taskkill；认不出/不是 qdrant
// 如实拒绝。这一条补的是真机上最常见的形状：用户自己在终端里起的 qdrant，面板上那枚
// 停止过去只会回 409，用户看到的就是「点这个停不了」。端口本来就空着＝幂等空操作。
func (l *Local) StopAny(ctx context.Context) (kb.LocalReading, error) {
	l.mu.Lock()
	proc, done := l.proc, l.done
	running := l.runningLocked()
	l.mu.Unlock()
	if running {
		return l.stopOwned(ctx, proc, done)
	}
	open, hostPort := l.portOpen()
	if !open {
		return l.Status(ctx)
	}
	if l.listenPids == nil { // 零值构造（测试里 &Local{} 直造）也有兜底
		l.listenPids, l.procImage, l.killTree = listeningPidsOn, processImageNameOf, killProcessTree
	}
	pids, err := l.listenPids(hostPort)
	if err != nil {
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("反查 %s 上在听的进程失败：%v——不代停", hostPort, err)
	}
	if len(pids) == 0 {
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("没查到 %s 上在听的进程（可能刚好退出了），不代停", hostPort)
	}
	for _, pid := range pids {
		name, err := l.procImage(pid)
		if err != nil {
			st, _ := l.Status(ctx)
			return st, fmt.Errorf("读不出 PID %d 的进程名（%v）——不代停", pid, err)
		}
		if !isQdrantImage(name) {
			st, _ := l.Status(ctx)
			return st, fmt.Errorf("%s 上应答的是 %s（PID %d），不是 Qdrant——不代停；要停它请在它自己的窗口里操作", hostPort, name, pid)
		}
	}
	for _, pid := range pids {
		if err := l.killTree(pid); err != nil {
			st, _ := l.Status(ctx)
			return st, fmt.Errorf("结束 %s 上的 Qdrant（PID %d）失败：%v", hostPort, pid, err)
		}
	}
	if !l.waitForPortGone(ctx) {
		st, _ := l.Status(ctx)
		return st, fmt.Errorf("已结束 %s 上的进程，但端口仍在应答——可能还有第二个实例在跑", hostPort)
	}
	return l.Status(ctx)
}

// isQdrantImage 映像名闸：只认 qdrant（.exe 可有可无、大小写不敏感）。多一个字符都不放行。
func isQdrantImage(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return n == "qdrant" || n == "qdrant.exe"
}

// waitForPortGone 等那个端口真的不再应答。判据用端口而不是进程表（本机口径）。
func (l *Local) waitForPortGone(ctx context.Context) bool {
	deadline := time.Now().Add(portGoneWait)
	for {
		if open, _ := l.portOpen(); !open {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(startPoll):
		}
	}
}

// portOpen 探一次 TCP：只回答「这个地址上有没有人在听」，不问对方是谁。
//
// 为什么在 exec 之前问这一句、/readyz 那一问不够：一份 0.0.0.0:6333 在听时，第二个实例仍能把
// 127.0.0.1:6333 抢走并盖住真库（本机实测，它不报地址冲突）。「readyz 没应答」并不等于
// 「可以放心再起一个」——只有端口本身空着才等于。
func (l *Local) portOpen() (bool, string) {
	hostPort := hostPortOf(l.r.base)
	if hostPort == "" {
		return false, ""
	}
	d := net.Dialer{Timeout: dialTimeout}
	c, err := d.DialContext(context.Background(), "tcp", hostPort)
	if err != nil {
		return false, hostPort
	}
	_ = c.Close()
	return true, hostPort
}

// hostPortOf 从 base URL 里取出 host:port；缺端口时补 Qdrant 的 REST 默认口。
//
// 补默认口是必需的而不是贴心：`http://127.0.0.1` 这种写法 url.Parse 认、Qdrant 也连得上，
// 但 Dial 会报 missing port——少了这一步，那条地址上的每一次启动都会被判成「端口空着」，
// 于是本函数要防的那件事故（起第二个实例）恰好防不住。
func hostPortOf(base string) string {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Host == "" {
		return ""
	}
	if u.Port() != "" {
		return u.Host
	}
	if u.Scheme == "https" {
		return net.JoinHostPort(u.Hostname(), "6334")
	}
	return net.JoinHostPort(u.Hostname(), "6333")
}

func orDefault(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// —— StopAny 的三步生产实现（netstat → tasklist → taskkill，都是 Windows 自带工具；
// 非 Windows 上如实说「这一步没实现」，绝不在认不出进程的机器上盲杀）。 ——

// listeningPidsOn 反查在 hostPort（host:port）上处于 LISTENING 的 PID 清单。
//
// 为什么用 netstat 而不是把 GetExtendedTcpTable 抄一遍：这一步只求「认出是谁」，一个月跑不了
// 几次的面板动作，不值得为它背一份 syscall 结构体对齐。同端口被多个 PID 听（SO_REUSEADDR 的
// 形状）时全部列出，映像名闸逐个过——放过任何一个非 qdrant 都等于没闸。
func listeningPidsOn(hostPort string) ([]int, error) {
	if runtime.GOOS != "windows" {
		return nil, fmt.Errorf("本机代停外部实例目前只在 Windows 上实现")
	}
	out, err := exec.Command("netstat", "-ano", "-p", "tcp").CombinedOutput()
	if err != nil {
		return nil, err
	}
	_, port, ok := strings.Cut(hostPort, ":")
	if !ok || port == "" {
		return nil, fmt.Errorf("地址里没有端口：%q", hostPort)
	}
	suffix := ":" + port
	seen := map[int]bool{}
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		// Windows 回包五列：Proto Local Foreign State PID；表头与 UDP 段没有 LISTENING 这一格。
		if len(f) < 5 || !strings.EqualFold(f[3], "LISTENING") {
			continue
		}
		// 后缀匹配而非全等：本机实测 0.0.0.0:6333 与 127.0.0.1:6333 会同时出现在表里，都要收。
		if !strings.HasSuffix(f[1], suffix) {
			continue
		}
		pid, err := strconv.Atoi(f[len(f)-1])
		if err != nil || pid <= 0 {
			continue
		}
		if !seen[pid] {
			seen[pid] = true
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

// processImageNameOf 读一个 PID 的映像名。tasklist 的 CSV 第一格就是它，ASCII 名字不受
// 控制台代码页影响；进程已经不在（刚好退出了）时如实报错，由调用方把「不代停」说全。
func processImageNameOf(pid int) (string, error) {
	if runtime.GOOS != "windows" {
		return "", fmt.Errorf("本机代停外部实例目前只在 Windows 上实现")
	}
	out, err := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH").CombinedOutput()
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(out))
	if line == "" || strings.HasPrefix(strings.ToLower(line), "info:") {
		return "", fmt.Errorf("进程 %d 已不在进程表里", pid)
	}
	if i := strings.Index(line, `"`); i >= 0 {
		if j := strings.Index(line[i+1:], `"`); j >= 0 {
			return line[i+1 : i+1+j], nil
		}
	}
	return "", fmt.Errorf("认不出 tasklist 的回包形状：%q", line)
}

// killProcessTree 结束一个 PID 及其子树。与 stopOwned 的 Kill 同一档语义（不优雅关闭）：
// Qdrant 的写入走 WAL，被结束之后的恢复是它自己的职责。
func killProcessTree(pid int) error {
	if runtime.GOOS != "windows" {
		return fmt.Errorf("本机代停外部实例目前只在 Windows 上实现")
	}
	out, err := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v（%s）", err, strings.TrimSpace(string(out)))
	}
	return nil
}
