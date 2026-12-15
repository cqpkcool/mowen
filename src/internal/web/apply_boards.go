// apply_boards.go：招聘看板清单（boards.json）的读写、每轮现读、以及「试抓一块看板」。
//
// 这一族过去的形状与 candidate.json 被第 14 轮补上之前一模一样：只有读者、没有写者。
// 界面上那句「未配置招聘源」后面点的就是 boards.json 这个文件路径，等于是让用户手抄一份
// JSON，而且抄完还要重启进程才生效——注册表是装配期用那份文件建好的快照。
// 现在的链路是：招聘源节点窗里那张表加一行（类型 / token / 上限 / 基址）→ 保存落盘 → 下一轮现读它
// → 想立刻知道这一行通不通就按「试抓」，它现抓一次并把站点那边的说法带回来。
//
// 三态口径与档案那一族同一条尺（用户 2026-11-02 裁定②）：
// 「文件不在」（真没配）／「文件在但读不出来」／「写了 N 条但一条都接不上」各说各话，
// 谁也不许被并成谁——后者会把人指去覆盖一份本来还能救的原文。
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/common"
)

// boardsHTTPTimeout 抓取与试抓共用的单次超时：与装配期那台客户端同值（factory.go），
// 两处不一样时「界面上试抓成功、下一轮抓取超时」就成了读不出来的差异。
const boardsHTTPTimeout = 15 * time.Second

// boardsProbeDefaultLimit 试抓一次的缺省条数上限：与 LoadBoards 对 limit<=0 的归一化同值。
// 不封顶的话一个手滑的 token 就能把整块看板拉回内存里数一遍。
const boardsProbeDefaultLimit = 50

// applyBoardService 招聘源清单的读写与试抓（handler.BoardService 的生产实现）。
type applyBoardService struct {
	// path 这份 boards.json 现在落在哪儿（现取，不在构造时冻结数据根）。
	// 由 factory 传入——common/rootlayout.go 的围栏钉的就是 factory.go 里那句拼接。
	path   func() string
	client *http.Client
	log    applypilot.Logger
}

// newApplyBoardService 构造。client 为 nil 时用一份带超时的默认客户端（试抓不该永久挂着）。
func newApplyBoardService(path func() string, client *http.Client, log applypilot.Logger) *applyBoardService {
	if client == nil {
		client = &http.Client{Timeout: boardsHTTPTimeout}
	}
	if log == nil {
		log = common.LogOf("ApplyBoards")
	}
	return &applyBoardService{path: path, client: client, log: log}
}

// boardPath 落点；没定数据根时回空串（调用方据此如实降级，绝不退化成相对路径去写盘）。
func (s *applyBoardService) boardPath() string {
	if s == nil || s.path == nil {
		return ""
	}
	return s.path()
}

// Load 现读清单。第二个返回值是「文件在、这一份读不出来」的病因（空串 = 读得出来，或真的没这个文件）。
func (s *applyBoardService) Load() ([]applypilot.BoardSpec, string) {
	p := s.boardPath()
	if p == "" {
		return nil, ""
	}
	specs, err := applypilot.LoadBoards(p)
	if err != nil {
		return nil, err.Error()
	}
	return specs, ""
}

// Save 整张清单原子落盘（界面上「保存」那一步，也是这一族的唯一写盘出口）。
//
// 空清单是合法输入——用户就是要关掉所有源；它落成 []，下一轮照实回「没配招聘源」。
// 原子写（temp + Rename）的理由与档案那一族相同：直接截断写会在写一半时把一份**可用**的
// 配置变成半截 JSON，比没保存更糟。
func (s *applyBoardService) Save(specs []applypilot.BoardSpec) error {
	p := s.boardPath()
	if p == "" {
		return fmt.Errorf("还没定数据根，招聘源没处可写")
	}
	if specs == nil {
		specs = []applypilot.BoardSpec{} // 落盘成 []，而不是 null：下一份读它的东西（含人手看）都该认出这是空清单
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("建招聘源目录失败：%w", err)
	}
	b, err := json.MarshalIndent(specs, "", "  ")
	if err != nil {
		return fmt.Errorf("招聘源序列化失败：%w", err)
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("写招聘源临时文件失败：%w", err)
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换招聘源文件失败：%w", err)
	}
	return nil
}

// Source 每轮现读的闭包（交进 applypilot.Deps.Boards）。
//
// 为什么不把注册表建好传进去就完事：界面上「保存」只改盘，不改内存里那份装配期快照。
// 旧形状下用户加完看板点「立即运行」照样回「未配置招聘源」，只能重启进程。
func (s *applyBoardService) Source() applypilot.BoardSource {
	return applypilot.NewBoardSource(s.boardPath, s.client)
}

// Probe 现抓一块看板一次，回「取回几条」。
//
// 用途是把「token 拼错」「这家换了接口」在用户按下保存的这一分钟说破——不然那些话只会出现在
// 下一轮调度的日志里，而界面上只多了一条「本轮没职位」。
// 归一化与抓取共用抓取器那一份判据（type 转小写、token 去空白），界面上填什么就按什么试。
func (s *applyBoardService) Probe(ctx context.Context, spec applypilot.BoardSpec) (int, error) {
	spec.Type = strings.ToLower(strings.TrimSpace(spec.Type))
	spec.Token = strings.TrimSpace(spec.Token)
	if spec.Limit <= 0 {
		spec.Limit = boardsProbeDefaultLimit
	}
	return applypilot.ProbeBoard(ctx, spec, s.client)
}
