// workflow_boards_handler.go：招聘源清单（boards.json）的三条 HTTP 出口（读 / 保存 / 试抓）。
//
// 这一族的旧形状与档案一样：只有读者、没有写者。界面上那句「未配置招聘源（请在
// <数据根>/applypilot/boards.json 配置）」等于是让用户手抄一份 JSON，抄完还要重启进程才生效。
// 现在这条链是：招聘源节点窗里那张表加一行 → 试抓一次（可选，当场知道通不通）→ 保存落盘 → 下一轮现读它
// （applypilot.BoardSource，见 workflow 那侧的每轮现读）。
//
// 三条出口共同的口径（用户 2026-11-02 裁定②）：走不通就说清是哪一种走不通。
// 文件不在（真没配）／文件在但读不出来（500 + 病因）／写了但一条都不认得（400 点名第几条）
// 三句话互不串门——把它们并成一句，用户就会去覆盖一份本来还能救的原文。

package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// boardsProfileMax 整张清单的请求体上限（1MB）。20 条看板用不到 4KB，
// 这一格只是不让一个坏客户端把任意大的体读进内存再落盘。
const boardsProfileMax = 1 << 20

// boardsMaxRows 一张清单最多几条：公开 posting API 一家一次 HTTP，几十家就把一轮拖成几分钟，
// 而界面那一格也不给人看那么长的表。超出直接 400，别静默裁掉后面几条。
const boardsMaxRows = 20

// BoardService 招聘源清单的读写与试抓。由 web 包实现（那边才有数据根与抓取客户端的装配），
// 这一层只认接口——nil 时三条出口统一降级 503（与档案那三条同一形状）。
type BoardService interface {
	// Load 现读盘上清单；第二个返回值是「文件在、这一份读不出来」的病因（空 = 读得出来或没这个文件）。
	Load() ([]applypilot.BoardSpec, string)
	// Save 整张清单原子落盘；空清单是合法输入（用户就是要关掉所有源）。
	Save([]applypilot.BoardSpec) error
	// Probe 现抓一块看板一次，回「取回几条」。走不通必须以 error 点名（404/401/解析失败都算）。
	Probe(ctx context.Context, spec applypilot.BoardSpec) (int, error)
}

// withBoards 注入招聘源服务。链式返回与 withCandidate 同一条路子：不动既有构造点。
func (h *WorkflowHandler) withBoards(bs BoardService) *WorkflowHandler {
	h.boards = bs
	return h
}

// boardsReady 未装配时三条出口一起降级，绝不回一句「已保存」而盘上什么都没变。
func (h *WorkflowHandler) boardsReady() bool { return h.boards != nil }

// boardsArray 把清单摊成回包数组（键名按 BoardSpec 的 json tag，界面上填的就是这几格）。
// 坏行也照原样给出——丢掉就没人看得见它，界面也就没法让用户去改一条自己读不到的配置。
func boardsArray(specs []applypilot.BoardSpec) jsonx.Array {
	arr := jsonx.NewArray()
	for _, s := range specs {
		arr.Add(jsonx.NewObject().
			Put("type", s.Type).Put("token", s.Token).
			Put("base_url", s.BaseURL).Put("limit", s.Limit))
	}
	return arr
}

// getBoards GET /api/ai/workflows/boards
//
// 三态分开走：没这个文件 ⇒ 200 + configured:false（正常空态）；
// 文件在却读不出来 ⇒ 500 + 病因（与档案 toggle 同口径：坏的时候不许说成不存在）；
// 读得出来 ⇒ 200 + 清单 + 能用的有几条 + 哪几条接不上（逐条点名）。
func (h *WorkflowHandler) getBoards(c *services.Ctx) error {
	if !h.boardsReady() {
		c.Fail(503, "BOARDS_NOT_READY", "招聘源模块未装配")
		return nil
	}
	specs, cause := h.boards.Load()
	if cause != "" {
		c.Fail(500, "BOARDS_LOAD_FAILED", cause)
		return nil
	}
	if len(specs) == 0 {
		c.Ok(jsonx.NewObject().Put("configured", false))
		return nil
	}
	c.Ok(jsonx.NewObject().Put("configured", true).
		Put("boards", boardsArray(specs)).
		Put("usable", len(applypilot.UsableBoards(specs))).
		Put("issues", strList(applypilot.BoardIssues(specs))))
	return nil
}

// saveBoards PUT /api/ai/workflows/boards（请求体就是那张数组，与盘上文件同一形状）
//
// 校验放在落盘之前，并且**整批**校验：收下三条里那条拼错类型的，等于存了一份下一轮读成
// 「没配招聘源」的配置——那正是这一轮要结束的形状。
func (h *WorkflowHandler) saveBoards(c *services.Ctx) error {
	if !h.boardsReady() {
		c.Fail(503, "BOARDS_NOT_READY", "招聘源模块未装配")
		return nil
	}
	// 不走 c.Body()：那条路会把非法 JSON 洗成空对象，于是「一个字节都没存」能回成「已保存」。
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, boardsProfileMax)
	raw, rerr := io.ReadAll(c.R.Body)
	if rerr != nil {
		c.Fail(400, "BOARDS_BAD_BODY", "读请求体失败（上限 1MB）："+rerr.Error())
		return nil
	}
	body := strings.TrimSpace(string(raw))
	if body == "" {
		// 空体与「清空所有源」是两件事：前者是坏请求，后者要显式发 []。这里拒收，别替用户关掉全部源。
		c.Fail(400, "BOARDS_BAD_BODY", "请求体是空的：这次不保存（要清掉所有招聘源请提交空数组 []）")
		return nil
	}
	var specs []applypilot.BoardSpec
	if err := json.Unmarshal([]byte(body), &specs); err != nil {
		c.Fail(400, "BOARDS_BAD_BODY", "招聘源 JSON 读不出来："+err.Error())
		return nil
	}
	if len(specs) > boardsMaxRows {
		c.Fail(400, "BOARDS_TOO_MANY", "一次最多存 "+strconv.Itoa(boardsMaxRows)+" 条招聘源，现在提交 "+
			strconv.Itoa(len(specs))+" 条：先删几条，别让我们每轮去敲那么多门")
		return nil
	}
	for i, s := range specs {
		// 与抓取同一把尺：先按抓取器会做的方式归一化（小写 / 去空白），再判它能不能用。
		s.Type = strings.ToLower(strings.TrimSpace(s.Type))
		s.Token = strings.TrimSpace(s.Token)
		specs[i] = s
		if why := applypilot.BoardIssue(s); why != "" {
			c.Fail(400, "BOARDS_BAD_ROW", "第 "+strconv.Itoa(i+1)+" 条存不下："+why+
				"（这一次一条都没落盘，改完再整批保存）")
			return nil
		}
	}
	if err := h.boards.Save(specs); err != nil {
		c.Fail(500, "BOARDS_SAVE_FAILED", err.Error())
		return nil
	}
	c.Ok(jsonx.NewObject().Put("configured", len(specs) > 0).
		Put("boards", boardsArray(specs)).
		Put("usable", len(applypilot.UsableBoards(specs))).
		Put("issues", strList(applypilot.BoardIssues(specs))))
	return nil
}

// probeBoard POST /api/ai/workflows/boards/probe（请求体是一条看板）
//
// 只抓不看库、不评分、不入库：它是「这一行配得对不对」的当场回话。取回 0 条不算失败
// ——看板通了但这一家没挂职位是真的，界面照实说 0。
func (h *WorkflowHandler) probeBoard(c *services.Ctx) error {
	if !h.boardsReady() {
		c.Fail(503, "BOARDS_NOT_READY", "招聘源模块未装配")
		return nil
	}
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, boardsProfileMax)
	raw, rerr := io.ReadAll(c.R.Body)
	if rerr != nil {
		c.Fail(400, "BOARDS_BAD_BODY", "读请求体失败："+rerr.Error())
		return nil
	}
	var spec applypilot.BoardSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		c.Fail(400, "BOARDS_BAD_BODY", "这条看板的 JSON 读不出来："+err.Error())
		return nil
	}
	spec.Type = strings.ToLower(strings.TrimSpace(spec.Type))
	spec.Token = strings.TrimSpace(spec.Token)
	if why := applypilot.BoardIssue(spec); why != "" {
		c.Fail(400, "BOARDS_BAD_ROW", "这条没法试抓："+why)
		return nil
	}
	n, err := h.boards.Probe(c.R.Context(), spec)
	if err != nil {
		// 站点那边的说法原样上屏（404/401/解析失败/超时）：这句是唯一的线索，
		// 换成「试抓失败」四个字就等于让用户对着一个猜不出形状的表单。
		c.Fail(502, "BOARDS_PROBE_FAILED", err.Error()+"（已经取回 "+strconv.Itoa(n)+" 条）")
		return nil
	}
	c.Ok(jsonx.NewObject().Put("jobs", n).Put("type", spec.Type).Put("token", spec.Token))
	return nil
}

// registerBoardRoutes 由 WorkflowHandler.register 调用（字面段必须排在 /:id 通配之前）。
func (h *WorkflowHandler) registerBoardRoutes(r *services.Router) {
	r.Get("/api/ai/workflows/boards", h.getBoards)
	r.Put("/api/ai/workflows/boards", h.saveBoards)
	r.Post("/api/ai/workflows/boards/probe", h.probeBoard)
}
