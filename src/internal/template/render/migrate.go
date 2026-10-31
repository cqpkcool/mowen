package render

// migrate.go：模板库改址的一次性搬迁（2026-10-24 存储改址）。
//
// 两条旧址，形状完全一样（都是「旧位置下那一层 resume-templates/」），所以共用同一条搬路：
//   1. **各员工工作目录**里的 resume-templates/——存储口径从「每个员工一份库」改成「数据根下全局一份」。
//  2. **数据根自己**那一层 resume-templates/——同一天库根改名成 template/，出厂那 9 份也释放进来。
//
// 为什么必须搬：那些文件若不动，用户的观感就是「我以前传的模板全没了」——而它们只是待在
// 一个没人再去读的目录里。删除更不行：那是唯一一份原件。
//
// 三条硬口径（都是丢稿的形状，任一放松都会变成没有回执的静默失败）：
//  1. **绝不覆盖**：目标已存在就换名（<id>-2 / -3…）；两个员工的库里都可能有一份「我的简历」，
//     后者盖掉前者就是丢稿，而界面上只会看到一份。出厂那 9 枚的名字**永远当作已占用**——
//     比的不是库根那个位置有没有文件（2026-10-24 真搬家之后那里是空的），而是它是不是出厂裸名
//     （判据在 freeStem）。于是一份叫 classic 的旧模板落成品时叫「classic-2」，而不是冒充「经典」。
//  2. **成对搬**：一份模板是 `<id>.html` + 可选的 `<id>.json`（配套数据）。名字因冲突改了，
//     数据必须用同一个新主干——改了模板名不改数据名，那份数据就挂到别人名下（串台）。
//  3. **搬成功才删源**：先落目标、再删源。中途失败留下的是「两边各一份」，而不是「两边都没有」。
import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// MigrateResumeTemplates 把 legacyBases（各员工工作目录）里 resume-templates/ 下的模板搬进全局库。
//
// 返回搬到全局库里的模板 id 清单（供调用方记一笔日志），以及搬运过程中遇到的错误汇总
// （单个文件失败不中断其余：一次卡住就把后面几份永远留在旧位置，那才是最坏的结果）。
// 没有旧库（目录不存在）是正常情况，不算错。
func MigrateResumeTemplates(globalBase string, legacyBases []string) ([]string, error) {
	base := ResumeLibraryBase(globalBase)
	if base == "" {
		return nil, errors.New("没有数据根，无法搬迁简历模板库")
	}
	globalDir := libraryDir(base)
	var moved []string
	var errs []string

	for _, legacy := range legacyBases {
		legacy = strings.TrimSpace(legacy)
		if legacy == "" {
			continue
		}
		srcDir := legacyLibraryDir(legacy)
		// 同一个目录不搬（旧库恰好就是新库那一层时，下面是「搬到自己」，白跑一遍）。
		if sameDir(srcDir, globalDir) {
			continue
		}
		entries, err := os.ReadDir(srcDir)
		if err != nil {
			// 没有旧库是最常见的情况（新装、或这个员工从没传过），静默跳过。
			continue
		}
		// 按主干归并：一份模板 = <id>.html/.htm（+ 可有可无的 <id>.json）。
		// 先扫一遍再动手，避免边搬边改目录内容时读到自己刚写进去的东西。
		stems := map[string]string{}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			ext := strings.ToLower(filepath.Ext(name))
			if ext == ".html" || ext == ".htm" {
				stems[strings.TrimSuffix(name, filepath.Ext(name))] = filepath.Ext(name)
			}
		}
		for stem, ext := range stems {
			// 目标主干：撞名就往后顺延（绝不覆盖）。
			dst := freeStem(globalDir, stem)
			if err := moveFile(filepath.Join(srcDir, stem+ext), filepath.Join(globalDir, dst+".html")); err != nil {
				errs = append(errs, fmt.Sprintf("%s：%v", stem, err))
				continue
			}
			// 配套数据跟着走，且用**同一个**新主干（见文件顶口径 2）。
			if jp := filepath.Join(srcDir, stem+".json"); fileExists(jp) {
				if err := moveFile(jp, filepath.Join(globalDir, dst+".json")); err != nil {
					errs = append(errs, fmt.Sprintf("%s.json：%v", stem, err))
				}
			}
			moved = append(moved, dst)
		}
		// 搬空的旧目录清掉（还有残留——比如没有配套模板的孤儿 .json——就留着，不递归删）。
		removeDirIfEmpty(srcDir)
	}

	if len(errs) > 0 {
		return moved, errors.New("搬迁简历模板库有 " + fmt.Sprint(len(errs)) + " 处没成：" + strings.Join(errs, "；"))
	}
	return moved, nil
}

// moveBuiltinsIntoGroupDir 把**还躺在库根**的那几枚出厂模板一次搬进 内置/ 那一层
// （2026-10-24 用户裁定「真搬家」：出厂件从「钉在库根」改成「住在库里那枚真的叫内置的目录」）。
//
// ⚠ 这一趟由 ReleaseBuiltinTemplates 在**补释放之前**调用，那个先后是承重的：
// 先释放的话 内置/classic.html 拿到的是出厂字节，用户改过版式的那一份（还躺在库根）随后被降格成
// 「classic-2」——他眼里的失效是「我改的经典版自己变回出厂的了」，而这是唯一一份原件。
// 搬在补之前，用户那一份才是 内置/ 里那一枚，释放那一步照旧「只补缺失」不动它。
//
// 为什么必须搬而不是让两格并存：id 那一侧不能改（存量画布的 workConfig.theme 里存的就是裸名 classic，
// 而 templateRel 现在把它指向 内置/classic.html），于是库根那一份同名文件变成**读不出来的影子**——
// 列举按盘扫会列出它，读按 id 走读到的是 内置/ 那一份，两件事同时为真就是 masquerade。
//
// 三条口径：
//  1. **只搬出厂名单里那几个裸名**，用户自己的东西一律不动它的门。
//  2. **目标位已被占 && 库根也有一份**时，输的是库根那一份：它顺延改名（classic-2…）留在库根，
//     降级成一枚普通用户模板。这样两种到达顺序都不留影子，也不覆盖任何东西。
//  3. 成对搬：<id>.html 与 <id>.json 一起走，改名时共用同一个新主干（与 MigrateResumeTemplates 同一条理由）。
//
// 返回这次真的动过的 id（搬进那一层的、以及被降格改名留在库根的那些，供调用方记日志）。
// 库根没有出厂件是常态（新装，或已搬过），不算错。调用方必须是 render 包内那一条释放路，
// 或自带 releaseMu 的调用点（这一趟直接改盘，没有锁就会和补释放交错）。
func moveBuiltinsIntoGroupDir(baseDir string) ([]string, error) {
	base := ResumeLibraryBase(baseDir)
	if base == "" {
		return nil, errors.New("没有数据根，无法搬出厂模板")
	}
	lib := libraryDir(base)
	group := filepath.Join(lib, BuiltinDirName)
	var moved []string
	var errs []string
	for _, id := range BuiltinIDs() {
		srcHTML := filepath.Join(lib, id+".html")
		if !fileExists(srcHTML) {
			continue // 库根没有这一枚：要么已经搬过，要么这一台机器上根本还没释放
		}
		srcJSON := filepath.Join(lib, id+".json")
		dstHTML := filepath.Join(group, id+".html")
		if fileExists(dstHTML) {
			// 口径 2：dst 已经是那一枚了，库根这份是同名影子——降格改名留在库根。
			stem := freeStem(lib, id)
			if err := moveFile(srcHTML, filepath.Join(lib, stem+".html")); err != nil {
				errs = append(errs, fmt.Sprintf("%s：%v", id, err))
				continue
			}
			if fileExists(srcJSON) {
				if err := moveFile(srcJSON, filepath.Join(lib, stem+".json")); err != nil {
					errs = append(errs, fmt.Sprintf("%s.json：%v", id, err))
				}
			}
			moved = append(moved, stem)
			continue
		}
		if err := moveFile(srcHTML, dstHTML); err != nil {
			errs = append(errs, fmt.Sprintf("%s：%v", id, err))
			continue
		}
		if fileExists(srcJSON) {
			if err := moveFile(srcJSON, filepath.Join(group, id+".json")); err != nil {
				errs = append(errs, fmt.Sprintf("%s.json：%v", id, err))
			}
		}
		moved = append(moved, id)
	}
	if len(errs) > 0 {
		return moved, fmt.Errorf("搬出厂模板进「%s」有 %d 份没成：%s", BuiltinDirName, len(errs), strings.Join(errs, "；"))
	}
	return moved, nil
}

// freeStem 在 dir 里找一个还没有被 <stem>.html / <stem>.json 占用的主干。
// 顺延上限 100：撞到一百份同名模板说明这一库已经不对劲了，宁可停下也不无限加后缀。
//
// ⚠ 第二种「占用」不看盘：**裸名撞上进出厂名单（IsBuiltin）就算被占**。
// 出厂那 9 枚 2026-10-24 起住在 内置/ 那一层，库根那个位置是**空的**，按盘比会判「没占用」——
// 于是一份叫 classic.html 的用户模板落到库根，而 templateRel 把 id "classic" 指向 内置/classic.html，
// 那一份刚落盘的永远读不出来，界面上「经典」那一行挂的却是别人的内容（masquerade，且没有任何回执）。
// 这一条把旧址搬迁与出厂搬家解耦：谁先跑都不会踩到那格。
func freeStem(dir, stem string) string {
	if stemFree(dir, stem) {
		return stem
	}
	for i := 2; i <= 100; i++ {
		cand := fmt.Sprintf("%s-%d", stem, i)
		if stemFree(dir, cand) {
			return cand
		}
	}
	return stem
}

// stemFree 一个主干在 dir 这一层能不能用：盘上没占、且不是一个出厂裸名（理由见 freeStem）。
func stemFree(dir, stem string) bool {
	if IsBuiltin(stem) {
		return false
	}
	return !fileExists(filepath.Join(dir, stem+".html")) && !fileExists(filepath.Join(dir, stem+".json"))
}

// moveFile 先试 rename（同一卷上是原子的一步），失败（跨卷/跨盘）再退成「复制 + 删源」。
// 源删不掉不算失败：目标已经落稳，留一份旧文件只是没清干净，比报失败让调用方以为没搬强。
func moveFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("建目标目录失败：%w", err)
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("读源文件失败：%w", err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("写目标文件失败：%w", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return fmt.Errorf("复制失败：%w", err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("落盘失败：%w", err)
	}
	_ = os.Remove(src)
	return nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// sameDir 两条路径是不是同一处（都是绝对路径才比得准；相对路径交给调用方保证）。
func sameDir(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}

// removeDirIfEmpty 目录空了就删掉它（非空时 os.Remove 自己会失败，忽略即可）。
func removeDirIfEmpty(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) > 0 {
		return
	}
	_ = os.Remove(dir)
}

// legacyLibraryDir 旧址那一层：<基目录>/resume-templates/。
// 库根改名成 template/ 之后，这一枚名字只剩搬迁在用——新代码一律走 libraryDir。
func legacyLibraryDir(base string) string {
	return filepath.Join(base, "resume-templates")
}
