package config

import (
	"strconv"
	"strings"
)

// props 是 java.util.Properties 的最小等价物：key=value，# 或 ! 起始行为注释。
//
// Go 标准库无 properties 解析。这里只实现本项目实际用到的子集：
//   - 忽略空行与注释行
//   - 支持 key=value 与 key:value
//   - 反斜杠续行与 unicode 转义在本项目配置中未使用，故不实现（避免引入行为偏差）
type props map[string]string

func newProps() props { return props{} }

// load 解析 properties 文本并合并进当前集合（后者覆盖前者）。
func (p props) load(text string) {
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		idx := strings.IndexAny(line, "=:")
		if idx < 0 {
			continue
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		if k != "" {
			p[k] = v
		}
	}
}

// get 取值，缺失返回空串。
func (p props) get(k string) string { return p[k] }

// set 写入值。
func (p props) set(k, v string) { p[k] = v }

// putAll 合并另一集合。
func (p props) putAll(o props) {
	for k, v := range o {
		p[k] = v
	}
}

// str 取字符串，空白回落 def。
func (p props) str(k, def string) string {
	v := strings.TrimSpace(p[k])
	if v == "" {
		return def
	}
	return v
}

// num 取 int，解析失败回落 def。
func (p props) num(k string, def int) int {
	n, err := strconv.Atoi(p.str(k, strconv.Itoa(def)))
	if err != nil {
		return def
	}
	return n
}

// numLong 取 int64，解析失败回落 def。
func (p props) numLong(k string, def int64) int64 {
	n, err := strconv.ParseInt(p.str(k, strconv.FormatInt(def, 10)), 10, 64)
	if err != nil {
		return def
	}
	return n
}

// boolean 取布尔，支持 true/1/yes/on。
func (p props) boolean(k string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(p[k]))
	if v == "" {
		return def
	}
	return v == "true" || v == "1" || v == "yes" || v == "on"
}

// parseBool 解析布尔字面量（用于内置默认值）。
func parseBool(s string) bool {
	v := strings.ToLower(strings.TrimSpace(s))
	return v == "true" || v == "1" || v == "yes" || v == "on"
}

// parseInt 解析 int 字面量，失败返回 0。
func parseInt(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return n
}

// parseLong 解析 int64 字面量，失败返回 0。
func parseLong(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// float 取 float64，解析失败回落 def。
func (p props) float(key string, def float64) float64 {
	n, err := strconv.ParseFloat(p.str(key, strconv.FormatFloat(def, 'f', -1, 64)), 64)
	if err != nil {
		return def
	}
	return n
}

// parseFloat 解析 float64 字面量，失败返回 0。
func parseFloat(s string) float64 {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return n
}
