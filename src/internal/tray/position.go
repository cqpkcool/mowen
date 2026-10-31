package tray

import "fmt"

// CenteredPositionFlag 拼出「把一张 w×h 的窗居中放进工作区」的那一枚浏览器参数。
//
// 为什么收成纯函数：工作区在哪块屏、是什么像素货币，都是带构建约束那一层的事；
// 「居中怎么算、读数坏了怎么办」是三平台都该一样长的判据，所以住在没有构建约束的这一侧
// （判据只长在带标签的那份里的话，它就没有行为用例 —— 本包一贯的分工）。
//
// 读数拿不到（工作区或窗的宽高 <=0）回空串：调用方不带这枚参数，让浏览器用它的默认位 ——
// 方向与本包其它的读数兜底相同，宁可不搬，不要搬错。
//
// 比工作区还大的窗夹回那块屏的左上角：一个负坐标的「居中位」比看得见糟得多。
func CenteredPositionFlag(areaX, areaY, areaW, areaH, w, h int) string {
	if areaW <= 0 || areaH <= 0 || w <= 0 || h <= 0 {
		return ""
	}
	x := areaX + (areaW-w)/2
	y := areaY + (areaH-h)/2
	if x < areaX {
		x = areaX
	}
	if y < areaY {
		y = areaY
	}
	return fmt.Sprintf("--window-position=%d,%d", x, y)
}
