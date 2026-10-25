package render

// userdata.go：一份用户模板的「配套数据」（<id>.json）。
//
// 它是上传那一刻由后台 agent 从上传文档里整理出来的 resume.json，与模板同名同目录，
// 按模板库条目的一部分一起管：列表里报它有、选中即用它预览、删模板时一起删。
//
// 为什么要落盘而不是只回包：这一栏的预览原本只有一份写死的样例数据（前端 _rtpSample），
// 用户上传一份自己的简历文档之后，预览里渲染出来的仍是「张三」——「我传进来的东西长什么样」
// 这个问题答不上来，也就没法当场判断 agent 整理得对不对。配套数据把「模板 + 它渲染出来的样子」
// 收成一条账，与内置模板同一套管理口径（列表里一项、点中即用、删除即清）。
//
// 三条口径，改这一族前先读：
//  1. 只有用户上传的那一族有它：出厂那 9 套释放到盘上时只带 .html，不配数据，
//     预览回落到面板那份写死样例（HasUserData 返回 false 就是这条回落的判据）。
//  2. `.json` 与 `.html` 同目录、同主干名，所以 listUserTemplates 仍只按 .html 计数——
//     配套数据不是一项独立模板，不会让模板库凭空多出一行。
//  3. 防穿越与 .html 同一只手：路径一律由 userDataPath 拼并校验仍落在模板目录内，
//     不在调用方各拼一遍（两把尺就会有一把忘了校验）。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// userDataExt 配套数据的扩展名（与模板的 .html 同主干）。
const userDataExt = ".json"

// userDataPath 模板 id → 配套数据的绝对路径，并校验仍落在模板库内（防穿越）。
// id 必须已是模板库里那个 id（SaveUserTemplate 的返回值），否则读写的不是同一份。
//
// 与 templatePath **共用同一条别名腿**（templateRel）：出厂那 9 枚的模板与数据必须落在同一层，
// 各拼各的表现是「模板搬到 内置/ 了，配套数据还留在库根」——那份数据从此没人读得到，
// 而界面上那一格照旧写着「没有配套数据」，用户看见的是「我的数据没了」。
func userDataPath(baseDir, id string) string {
	return filepath.Join(libraryDir(baseDir), filepath.FromSlash(templateRel(id))+userDataExt)
}

// insideLibrary 一条绝对路径是不是仍在模板库（<数据根>/template/）里。
// SaveUserTemplate / DeleteUserTemplate / TemplateBytes / 本文件的读写共用这一手判据。
func insideLibrary(baseDir, p string) bool {
	dir := filepath.Clean(libraryDir(baseDir))
	return strings.HasPrefix(filepath.Clean(p), dir+string(os.PathSeparator))
}

// SaveUserData 保存（覆盖式）一份模板的配套数据。id 为模板库里那个 id。
// 字节原样落盘：调用方交进来的应当是 render.ValidateDocData 扶正后的 rep.JSON，本函数不再解析一遍
// （再解析一次就是第二把尺，而「存进去的不是合法 JSON」这件事在上游已经判过了）。
func SaveUserData(baseDir, id string, data []byte) error {
	if baseDir == "" {
		return fmt.Errorf("没有可用的数据根目录，无法保存模板配套数据")
	}
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("缺少模板 id，无法保存配套数据")
	}
	// id 可以带目录（`a/b/x`），但穿越 / 绝对路径 / 非法段名一律拒（判据见 tree.go 的 validTplID）。
	if err := validTplID(id); err != nil {
		return err
	}
	// 与 SaveUserTemplate 同一只手：id 可以带目录，建的是这份数据的父目录而不只是库根。
	p := userDataPath(baseDir, id)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("创建模板目录失败：%w", err)
	}
	if !insideLibrary(baseDir, p) {
		return fmt.Errorf("模板 id 不合法：%s", id)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		return fmt.Errorf("写入模板配套数据失败：%w", err)
	}
	return nil
}

// UserDataBytes 取一份模板的配套数据；没有配套数据时返回的错误可用 os.IsNotExist 判。
func UserDataBytes(baseDir, id string) ([]byte, error) {
	if baseDir == "" || strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("读不到模板配套数据：缺少数据根目录或模板 id")
	}
	if err := validTplID(id); err != nil {
		return nil, err
	}
	p := userDataPath(baseDir, id)
	if !insideLibrary(baseDir, p) {
		return nil, fmt.Errorf("模板 id 不合法：%s", id)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// HasUserData 这份模板有没有配套数据。列表回包与预览回落都按它判，不去猜文件在不在。
func HasUserData(baseDir, id string) bool {
	if baseDir == "" || strings.TrimSpace(id) == "" {
		return false
	}
	// 判「没有」而不是报错：这一格是列表与预览回落的判据，坏 id 与「这份没有配套数据」
	// 对调用方是同一件事（都不去读），不该让整次列举因为一行坏 id 炸掉。
	if validTplID(id) != nil {
		return false
	}
	p := userDataPath(baseDir, id)
	if !insideLibrary(baseDir, p) {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Size() > 0
}

// deleteUserData 删掉配套数据。**没有配套数据不算失败**：内置模板、以及早于这一族上传的
// 用户模板都没有它，删模板这件事不该因为「顺带那份不存在」而报死。
func deleteUserData(baseDir, id string) {
	if baseDir == "" || strings.TrimSpace(id) == "" {
		return
	}
	p := userDataPath(baseDir, id)
	if !insideLibrary(baseDir, p) {
		return
	}
	_ = os.Remove(p)
}
