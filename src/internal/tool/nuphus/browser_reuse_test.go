package nuphus

import "testing"

// sameTabURL 是「已打开就复用、不新开标签」的判定核心，这里把边界钉死。
func TestSameTabURL(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{"完全相同", "https://www.51job.com/", "https://www.51job.com/", true},
		{"baidu 带 query 完全相同", "https://www.baidu.com/s?wd=muse", "https://www.baidu.com/s?wd=muse", true},
		{"一方无 query 忽略跟踪参数", "https://www.51job.com/", "https://www.51job.com/?from=app", true},
		{"双方带 query 不同则不等", "https://www.baidu.com/s?wd=muse", "https://www.baidu.com/s?wd=gpt", false},
		{"path 不同", "https://www.51job.com/", "https://www.51job.com/jobs", false},
		{"scheme 不同", "http://example.com", "https://example.com", false},
		{"裸 host 缺省 https 视为同", "www.51job.com", "https://www.51job.com/", true},
		{"host 大小写不敏感", "HTTPS://WWW.51JOB.COM/", "https://www.51job.com/", true},
		{"about:blank 不误复用真页", "about:blank", "https://www.51job.com/", false},
		{"空串不误判", "", "https://www.51job.com/", false},
		{":80 端口归一", "http://example.com:80/", "http://example.com/", true},
	}
	for _, c := range cases {
		if got := sameTabURL(c.a, c.b); got != c.want {
			t.Errorf("%s: sameTabURL(%q,%q)=%v want %v", c.name, c.a, c.b, got, c.want)
		}
	}
}
