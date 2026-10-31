package config

// worklayout.go：数据根那一圈公共工作目录 `<数据根>/work` 的形状与旧树搬迁。

//

// 2026-10-27 用户裁定把三棵直接躺在数据根下的树（temp / template / uploads）并进同一枚父目录：

// 文件工具的沙箱因此只需多认**一个圈**，而不是三处各判一次前缀包含。

//

// 两处 path accessor 也住在这里（WorkDir / UploadsDir）：uploads 旧状是八个调用点

// 各拼一次字面量 "uploads"，改路径时漏掉任何一处，症状都是「附件写进去、读不出来」这种静默失败，

// 而它看起来更像业务 bug，没人会怀疑到路径拼接上。

import (
	"os"

	"path/filepath"

	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
)

// legacyWorkNames 旧形状里直接躺在数据根下、如今该住进 work/ 的那三棵。

var legacyWorkNames = []string{common.TempDirName, common.TemplateDirName, common.UploadsDirName}

// migrateIntoWork 把 `<数据根>/<那一棵>` 整目录改名搬进 `<数据根>/work/<那一棵>`，

// 返回搬动过的名字。绝不做的事：删除、合并、覆盖。

//

// 目标已存在就原样不动（只 WARN）：那是「搬过一半」或「第二枚进程抢先搬完」两种情况之一，

// 此时旧的工作位置里可能正被人握着句柄，硬搬会把活干到一半的文件抽走。留下的代价是

// 那一轮启动看不到旧目录里的东西 —— 可见的缺失远好过不可见的错乱。

//

// 用 os.Rename 而不是拷贝：同一枚数据根之下必然同卷，rename 是原子的，要么整棵搬成、

// 要么什么都没发生，不会留下「一半在新的一半在旧的」那种盘上状态。

func migrateIntoWork(dataRoot string) ([]string, error) {

	work := common.WorkDirOf(common.AbsNorm(dataRoot))

	// 只建父目录 work 本身，绝不预建 work/temp、work/uploads：Windows 的 os.Rename 对

	// 「目标目录已存在」一律失败，哪怕那是枚刚建出来的空目录（实测 CreateDirectory 之后

	// 同卷 MoveFileEx 报 EEXIST）。子目录统一交给随后的 BindWorkRoot。

	if err := common.EnsureDir(work); err != nil {

		return nil, err

	}

	var moved []string

	for _, name := range legacyWorkNames {

		from, to, skip, err := planMoveIntoWork(dataRoot, work, name)

		if err != nil {

			return moved, err

		}

		if skip {

			continue

		}

		if _, err := os.Stat(to); err == nil {

			// 目标已在＝上一轮搬过（或第二枚进程抢先搬完）。此时旧位置若有真东西，原样留着

			// 别动——它可能正被人握着句柄，硬搬会把活干到一半的文件抽走；只是枚空壳就顺手收掉，

			// 免得数据根下永久留一棵看得到、点进去却什么都没有的目录。

			if isEmptyDir(from) {

				if err := os.Remove(from); err == nil {

					log.Info("旧位置已是一只空壳，收掉: " + from)

				}

			} else {

				log.Warn("目标已存在，旧目录原样保留不搬: " + from + " -> " + to)

			}

			continue

		}

		if err := os.Rename(from, to); err != nil {

			return moved, err

		}

		moved = append(moved, name)

	}

	return moved, nil

}

// isEmptyDir 该目录是否一只空壳（读不到、不是目录都算「不空」＝不动它）。

func isEmptyDir(p string) bool {

	entries, err := os.ReadDir(p)

	if err != nil {

		return false

	}

	return len(entries) == 0

}

// planMoveIntoWork 判定「这一棵到底该不该搬」，纯函数、不碰盘（源不存在 / 数据根空白时 skip）。

// 分出来只为可测：搬迁族真正会写坏盘的那一步是 rename，而「该不该动」这条判据必须能离线钉住。

func planMoveIntoWork(dataRoot, work, name string) (from, to string, skip bool, err error) {

	if strings.TrimSpace(dataRoot) == "" || strings.TrimSpace(name) == "" {

		return "", "", true, nil

	}

	from = filepath.Join(common.AbsNorm(dataRoot), name)

	to = filepath.Join(work, name)

	if from == work || strings.HasPrefix(from, work+string(filepath.Separator)) {

		return "", "", true, nil // 源本身已在圈内（装配传错了根）：搬它会把自己塞进自己

	}

	st, statErr := os.Stat(from)

	if statErr != nil {

		return "", "", true, nil // 不存在（或读不到）＝没东西可搬，不算失败

	}

	if !st.IsDir() {

		return "", "", true, nil // 同名普通文件不是我们要搬的那一棵，留着别乱动

	}

	return from, to, false, nil

}

// WorkDir 公共工作目录 `<数据根>/work`（暂存、模板库、上传附件三棵树同住这一圈）。

func (c *aiManagementConfig) WorkDir() string {

	return common.WorkDirOf(c.rootDir)

}

// UploadsDir 上传附件目录 `<数据根>/work/uploads`。

func (c *aiManagementConfig) UploadsDir() string {

	return common.UploadsDirOf(c.rootDir)

}

// rootEntryNames 数据根第一层的条目名字，只读一层、不递归。

//

// 分出来只为可测：下面那条判据吃的是**盘上此刻有什么**，而「盘上有什么」在临时目录里

// 造得出，没必要为它启动整枚配置。

func rootEntryNames(dataRoot string) ([]string, error) {

	ds, err := os.ReadDir(dataRoot)

	if err != nil {

		return nil, err

	}

	names := make([]string, 0, len(ds))

	for _, d := range ds {

		names = append(names, d.Name())

	}

	return names, nil

}

// unregisteredRootWarning 现读数据根第一层，返回「有 n 枚一级条目不在清单上」那句 WARN 文案；
// 全登记、根名为空、或根读不出时返回空串，调用方据此决定要不要出声。
//
// 只报名字、绝不删盘上任何东西：这张清单的作用是「让脏根可见」，不是「自动打扫」。
// 自动删除会把用户自己放进数据根的目录判成垃圾吃掉，那是这次整理要避免的另一半事故。
//
// 返回文案而不是直接打日志：判据的靶子是**名单**，不是日志出口。把 log.Warn 留在这里，
// 想验「脏根真的会响」就得去接日志管线（一条能被「测试自己没接上」放过的判据）；
// 返回串之后，变异体把 `if len(unknown)==0` 反过来写，第一条用例就当众红。
//
// 读不出名单时返回空串而不是报错：数据根本身已经坏了那条由启动路径自己报，
// 这里重复一条只会把真正那条根因盖住。
//
// 必须排在 migrateIntoWork **之后**调用：老根上 temp/template/uploads 还躺在第一层，
// 先报就会每轮启动刷一条「三枚未登记」的假红，把真残留埋掉。这条次序由
// TestUnregisteredRootWarningOrder 现读现验（搬迁前非空、搬迁后为空）。
func unregisteredRootWarning(dataRoot string) string {
	if strings.TrimSpace(dataRoot) == "" {
		return ""
	}
	names, err := rootEntryNames(dataRoot)
	if err != nil {
		return ""
	}
	return common.UnregisteredWarning(names)
}
