// 混合模式表：名字 ↔ 算子编号，以及「这张表覆盖哪些模式」的唯一出处。
//
// 为什么这张表在 fx 而不是 impl：PSD 文件里存的是 4 字节键（"mul "、"sLit"），
// impl 负责键→可读名（读侧的图层清单已经这么报），fx 负责可读名→公式。
// 两张表的角色不同，但必须逐名对齐——
// impl 那面有一格用例专门把键表的每个值喂进 ModeByName，抓「改了名忘了改表」。
package fx

// Mode 一种混合模式。零值 ModeUnknown 特意留成「不认识」：
// 读侧遇到 Photoshop 的私有键（比如 "plcl"）时不能悄悄落到 Normal，那会把整张图合成错。
type Mode int

const (
	ModeUnknown Mode = iota
	ModePassThrough
	ModeNormal
	ModeDissolve
	ModeDarken
	ModeMultiply
	ModeColorBurn
	ModeLinearBurn
	ModeDarkerColor
	ModeLighten
	ModeScreen
	ModeColorDodge
	ModeLinearDodge
	ModeLighterColor
	ModeOverlay
	ModeSoftLight
	ModeHardLight
	ModeVividLight
	ModeLinearLight
	ModePinLight
	ModeHardMix
	ModeDifference
	ModeExclusion
	ModeSubtract
	ModeDivide
	ModeHue
	ModeSaturation
	ModeColor
	ModeLuminosity
)

// modeNames 顺序必须与上面的常量一一对应；ModeByName 与 Names 都从这一条出处取。
var modeNames = map[Mode]string{
	ModePassThrough:  "pass-through",
	ModeNormal:       "normal",
	ModeDissolve:     "dissolve",
	ModeDarken:       "darken",
	ModeMultiply:     "multiply",
	ModeColorBurn:    "color burn",
	ModeLinearBurn:   "linear burn",
	ModeDarkerColor:  "darker color",
	ModeLighten:      "lighten",
	ModeScreen:       "screen",
	ModeColorDodge:   "color dodge",
	ModeLinearDodge:  "linear dodge",
	ModeLighterColor: "lighter color",
	ModeOverlay:      "overlay",
	ModeSoftLight:    "soft light",
	ModeHardLight:    "hard light",
	ModeVividLight:   "vivid light",
	ModeLinearLight:  "linear light",
	ModePinLight:     "pin light",
	ModeHardMix:      "hard mix",
	ModeDifference:   "difference",
	ModeExclusion:    "exclusion",
	ModeSubtract:     "subtract",
	ModeDivide:       "divide",
	ModeHue:          "hue",
	ModeSaturation:   "saturation",
	ModeColor:        "color",
	ModeLuminosity:   "luminosity",
}

// Name 模式的可读名；未知模式回 "unknown"。
func (m Mode) Name() string {
	if s, ok := modeNames[m]; ok {
		return s
	}
	return "unknown"
}

// String 让告警与台账直接打印可读名。
func (m Mode) String() string { return m.Name() }

// ModeByName 可读名 → 模式。大小写与首尾空白不敏感，认不出回 (ModeUnknown, false)。
func ModeByName(name string) (Mode, bool) {
	want := normalizeName(name)
	for m, s := range modeNames {
		if normalizeName(s) == want {
			return m, true
		}
	}
	return ModeUnknown, false
}

// Names 全部可读模式名，供工具的参数说明与错误文案列清单。
func Names() []string {
	out := make([]string, 0, len(modeNames)-1)
	for m := ModePassThrough; m <= ModeLuminosity; m++ {
		out = append(out, modeNames[m])
	}
	return out
}

// LayerModes 全部图层混合模式，Photoshop 菜单顺序，不含 PassThrough（它不是像素模式，
// 而是图层栈的展开方式，由读侧/合成栈处理）。
//
// 顺序有意义：台账与用例按这条顺序逐模式点名，漏一个就是少一格判决。
// 源:crates/color/src/blend.rs:61-90（LAYER_MODES，27 条）。
func LayerModes() []Mode {
	out := make([]Mode, 0, int(ModeLuminosity)-int(ModeNormal)+1)
	for m := ModeNormal; m <= ModeLuminosity; m++ {
		out = append(out, m)
	}
	return out
}

// normalizeName 折叠空白、统一小写，让 "Soft  Light" 与 "soft light" 认成同一条。
func normalizeName(s string) string {
	prevSpace := true
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch r {
		case ' ', '\t', '_', '-':
			if !prevSpace {
				out = append(out, ' ')
				prevSpace = true
			}
		default:
			prevSpace = false
			if r >= 'A' && r <= 'Z' {
				r += 'a' - 'A'
			}
			out = append(out, r)
		}
	}
	return string(out)
}
