package spi_test

// 读侧覆盖率的判据：ParaPatch / CharPatch 里每一个写得动的字段，都必须有一个键名递出去。
//
// 为什么单独立一本而不是靠 impl 那边的用例：那边只验「读到的值对不对」，验不出
// 「有一个字段压根没递」。漏一格的形状是稳定的绿——模板里明明写着段后距，
// 复刻出来没有，而回执一句都不会说。

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// wireExcluded 有意不递的字段，逐个带理由；这张名单之外少递一格就是这本判决要抓的东西。
var wireExcluded = map[string]string{
	// 样式自己的 w:pPr 里出现 pStyle 是坏文件，且那一枚属于段落而不是样式定义。
	"ParaPatch.StyleID": "样式定义不套样式",
	// 写侧没有段落边框的旋钮（这四个字段在 ParaPatch 上本来就标着「只读」）。
	"ParaPatch.BorderTop":    "写侧无旋钮，由读侧进 Dropped 点名",
	"ParaPatch.BorderBottom": "写侧无旋钮，由读侧进 Dropped 点名",
	"ParaPatch.BorderLeft":   "写侧无旋钮，由读侧进 Dropped 点名",
	"ParaPatch.BorderRight":  "写侧无旋钮，由读侧进 Dropped 点名",
}

// snakeStructName 字段名 → 记法（首字母大写的驼峰转下划线小写，ID 这类连写按词尾处理）。
func snakeStructName(s string) string {
	var b []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if i > 0 && !(s[i-1] >= 'A' && s[i-1] <= 'Z') {
				b = append(b, '_')
			}
			b = append(b, c+('a'-'A'))
			continue
		}
		b = append(b, c)
	}
	return string(b)
}

// assertCovers 要求 sample 的每个字段（除名单里的）都能在 keys 里找到同名键。
func assertCovers(t *testing.T, typeName string, sample any, keys []string) {
	t.Helper()
	tp := reflect.TypeOf(sample)
	if len(keys) == 0 {
		t.Fatalf("%s 的键名清单是空的——反射没拿到标签就是这一层坏了", typeName)
	}
	have := map[string]bool{}
	for _, k := range keys {
		have[k] = true
	}
	var missed []string
	for i := 0; i < tp.NumField(); i++ {
		f := tp.Field(i)
		if why, ok := wireExcluded[typeName+"."+f.Name]; ok {
			if have[snakeStructName(f.Name)] {
				t.Errorf("%s.%s 说好不递（%s），却出现在键名清单里", typeName, f.Name, why)
			}
			continue
		}
		// Line 是唯一一格变两格：行距的记法是 line_rule + line_value 成对。
		want := []string{snakeStructName(f.Name)}
		if f.Name == "Line" {
			want = []string{"line_rule", "line_value"}
		}
		for _, k := range want {
			if !have[k] {
				missed = append(missed, f.Name+"→"+k)
			}
		}
	}
	if len(missed) > 0 {
		t.Fatalf("%s 里有 %d 个字段递不出去：%v。补进补丁那一层，或写进 wireExcluded 并给出理由。",
			typeName, len(missed), missed)
	}
	// 名单也不能只增不减：里面每一条都得真是那个类型上的字段。
	for key := range wireExcluded {
		if !strings.HasPrefix(key, typeName+".") {
			continue
		}
		field := strings.TrimPrefix(key, typeName+".")
		if _, ok := tp.FieldByName(field); !ok {
			t.Errorf("wireExcluded 里的 %s 已经不是 %s 的字段了，名单该删", field, typeName)
		}
	}
}

func TestStyleWireCoversCharPatch(t *testing.T) {
	assertCovers(t, "CharPatch", spi.CharPatch{}, spi.CharPatchWireKeys())
}

func TestStyleWireCoversParaPatch(t *testing.T) {
	assertCovers(t, "ParaPatch", spi.ParaPatch{}, spi.ParaPatchWireKeys())
}

// TestStyleWireKeysAreDistinct 键名不能重复：重复的标签会让一格被后写的顶掉，
// 而反射出来的清单看着条数正好，谁也不响。
func TestStyleWireKeysAreDistinct(t *testing.T) {
	for name, keys := range map[string][]string{
		"char": spi.CharPatchWireKeys(), "para": spi.ParaPatchWireKeys(), "style": spi.StyleWireKeys(),
	} {
		seen := map[string]bool{}
		for _, k := range keys {
			if seen[k] {
				t.Fatalf("%s 的键名 %q 出现了两次", name, k)
			}
			seen[k] = true
		}
	}
}
