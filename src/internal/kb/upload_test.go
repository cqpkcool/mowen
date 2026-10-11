package kb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// 上传入库的判点全部对着「界面以为传上去了、磁盘与向量库里其实没有」这一族形态：
// ① 文件只落在 <源目录>/kb-uploads/ 那一格，且落盘字节与传入逐字相同（否则下一次增量按的是
//    另一份内容的哈希，用户重传同一份也永远判不出「没变」）；
// ② 任一枚不合法 → 整批退回，一份都不落盘（只收能收的那几枚，用户会以为整批都进去了）；
// ③ 环境没就位 → 先退回再落盘，不能反过来（重试一次就叠一份，而失败在界面上看着像成功）；
// ④ 入库失败不回滚（已写下的文件是用户放进目录的真东西）；
// ⑤ 地址覆写要一路走到向量库实例与台账那一列，不能只把句柄换个名字。

// up 造一枚待上传文件。
func up(name, content string) UploadedFile {
	return UploadedFile{Name: name, Data: []byte(content)}
}

// uploadDirOf 上传子目录在源目录里的那一格。
func uploadDirOf(dir string) string { return filepath.Join(dir, UploadDirName) }

// assertNothingWritten 判「这批一份都没落盘」：连子目录本身都不该出现（MkdirAll 排在整批校验之后）。
func assertNothingWritten(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(uploadDirOf(dir)); !os.IsNotExist(err) {
		t.Errorf("整批退回之后上传子目录却出现了（err=%v）：那份目录会带着半批文件被下一次扫描收进去", err)
	}
}

func readUpload(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(uploadDirOf(dir), name))
	if err != nil {
		t.Fatalf("读不回上传的 %s: %v", name, err)
	}
	return string(data)
}

// mustRejectedUpload 判「这一档是用户能自己改好再传一次的」那个类型标记。
//
// 只断言错误文案不够：HTTP 那一头认的是类型（IsRejectedUpload → 400），类型掉了就是
// 「文件名打错一个字母 → 500」，而文案照旧一模一样，盘上谁也复现不出来。
func mustRejectedUpload(t *testing.T, err error) {
	t.Helper()
	if !IsRejectedUpload(err) {
		t.Fatalf("错误 %v 没带「整批退回」的类型标记：出口会把它报成 500", err)
	}
}

func TestIngestUploadWritesSubdirAndIndexes(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "own.md", para("存量", 2))
	svc, _, st, m := newIngestService(t, ingestConfig())
	ctx := context.Background()
	first, second := para("甲", 3), para("乙", 2)

	// 先按整目录那条路灌一次：上传必须长在「已经有一篇存量」的账上，否则下面那笔账面
	// 全是首轮的数字，判不出「上传有没有动到用户自己那一篇」。
	seedBase, seed, err := svc.Ingest(ctx, "w1", "文档库", dir)
	if err != nil || seed.Added != 1 {
		t.Fatalf("铺垫存量那一篇失败: base=%+v err=%v", seed, err)
	}

	res, err := svc.IngestUploadAt(ctx, "w1", "文档库", dir, "",
		[]UploadedFile{up("首篇.md", first), up("第二篇.txt", second)})
	if err != nil {
		t.Fatalf("上传入库失败: %v", err)
	}
	want := []string{UploadDirName + "/首篇.md", UploadDirName + "/第二篇.txt"}
	if strings.Join(res.Written, ",") != strings.Join(want, ",") {
		t.Errorf("落盘点名 = %v，期望 %v（顺序与传入一致，面板靠它逐枚回执）", res.Written, want)
	}
	if got := readUpload(t, dir, "首篇.md"); got != first {
		t.Errorf("落盘内容与传入不符：读到 %d 字节，期望 %d 字节", len(got), len(first))
	}
	if got := readUpload(t, dir, "第二篇.txt"); got != second {
		t.Error("第二篇的字节被打乱了")
	}

	ing := res.Ingest
	if ing.Scanned != 3 || ing.Added != 2 || ing.Unchanged != 1 || ing.Failed != 0 || ing.Pruned != 0 {
		t.Errorf("账面 = 扫 %d/新 %d/未变 %d/败 %d/删 %d，期望 3/2/1/0/0（存量的那篇既不该重灌也不该被剪）",
			ing.Scanned, ing.Added, ing.Unchanged, ing.Failed, ing.Pruned)
	}
	if res.Base.ID != seedBase.ID {
		t.Errorf("上传另起了一个库（%s 而不是 %s）：同一目录两处各一半账", res.Base.ID, seedBase.ID)
	}
	if ing.Chunks == 0 || st.pointCount() != seed.Chunks+ing.Chunks {
		t.Errorf("向量库点数 %d 对不上两轮写入之和 %d（存量那篇 %d + 本轮 %d）",
			st.pointCount(), seed.Chunks+ing.Chunks, seed.Chunks, ing.Chunks)
	}
	if res.Base.DocCount != 3 {
		t.Errorf("台账篇数 = %d，期望 3（三篇都在同一张账上，这才是「面板与节点说的是同一批文档」）", res.Base.DocCount)
	}
	for _, name := range []string{"首篇.md", "第二篇.txt"} {
		id := DocID(res.Base.ID, filepath.Join(uploadDirOf(dir), name))
		if d := docByID(t, m, res.Base.ID, id); d == nil {
			t.Errorf("台账里没有上传的那篇 %s：DocID 的口径与扫描侧不一致", name)
		} else if d.SourceName != name {
			t.Errorf("source_name = %q，期望 %q", d.SourceName, name)
		}
	}
}

// TestIngestUploadRejectsWholeBatchOnBadExt 一枚不合法就整批退回，且退回的那句要能让人自救：
// 点名是哪几枚、旧格式该另存成什么、当前的白名单现值是什么。
func TestIngestUploadRejectsWholeBatchOnBadExt(t *testing.T) {
	dir := t.TempDir()
	svc, _, _, _ := newIngestService(t, ingestConfig())

	_, err := svc.IngestUploadAt(context.Background(), "w1", "文档库", dir, "",
		[]UploadedFile{up("好的.md", para("甲", 1)), up("旧文档.doc", "x"), up("说明", "x")})
	if err == nil {
		t.Fatal("混进两枚不收的还整批收下了")
	}
	mustRejectedUpload(t, err)
	msg := err.Error()
	for _, want := range []string{"2 枚", "旧文档.doc", ".docx", "说明", "没有扩展名", ".pdf"} {
		if !strings.Contains(msg, want) {
			t.Errorf("退回的那句漏了 %q：%s", want, msg)
		}
	}
	assertNothingWritten(t, dir)
	if _, err := os.Stat(filepath.Join(dir, "好的.md")); err == nil {
		t.Error("整批退回却把合法的那枚写进了源目录根上")
	}
}

func TestIngestUploadRejectsOversizeWithoutWriting(t *testing.T) {
	dir := t.TempDir()
	cfg := ingestConfig()
	cfg.MaxFileBytes = 64
	svc, _, _, _ := newIngestService(t, cfg)

	big := strings.Repeat("字", 40)
	_, err := svc.IngestUploadAt(context.Background(), "w1", "文档库", dir, "",
		[]UploadedFile{up("超大.md", big)})
	if err == nil {
		t.Fatal("超出单篇上限的收下了")
	}
	mustRejectedUpload(t, err)
	if !strings.Contains(err.Error(), "64") || !strings.Contains(err.Error(), "120") {
		t.Errorf("超限时那句没带上两个字节数（上限与实际）：%s", err)
	}
	assertNothingWritten(t, dir)
}

func TestSafeUploadNamePurifies(t *testing.T) {
	// 递进来的名字是客户端给的，形状不受控：完整路径、反斜杠、点号都真的在野出现过。
	// 判的是「收成平铺的 basename」而不是「报错」——报错会让一次正常上传白丢。
	for _, c := range []struct{ raw, want string }{
		{`..\..\evil.md`, "evil.md"},
		{"/etc/passwd.md", "passwd.md"},
		{`notes\子文档.txt`, "子文档.txt"},
		{"  首篇.md  ", "首篇.md"},
		{"a.md", "a.md"},
	} {
		got, err := SafeUploadName(c.raw)
		if err != nil {
			t.Errorf("%q 本应收成 %q，却报 %v", c.raw, c.want, err)
			continue
		}
		if got != c.want {
			t.Errorf("%q 收成 %q，期望 %q", c.raw, got, c.want)
		}
	}
	for _, raw := range []string{"", "   ", ".", "..", `..\..`} {
		if got, err := SafeUploadName(raw); err == nil {
			t.Errorf("%q 竟然收下了（落成 %q）：那会写进上传目录本身", raw, got)
		}
	}
	long := strings.Repeat("a", maxUploadNameLen+1) + ".md"
	if _, err := SafeUploadName(long); err == nil || !strings.Contains(err.Error(), "文件名过长") {
		t.Errorf("超长名的报错没点名长度这一档：%v", err)
	}

	// 净化必须真的落到「上传子目录里的那一枚平铺文件」：越界形状的名字不能成为第二道闸的漏网，
	// 因为整条路径上只有这一处在把关文件名。判据拿真落点量，而不是拿函数返回值看一眼。
	dir := t.TempDir()
	svc, _, _, _ := newIngestService(t, ingestConfig())
	res, err := svc.IngestUploadAt(context.Background(), "w1", "文档库", dir, "",
		[]UploadedFile{up(`..\..\escape.md`, para("逃", 1))})
	if err != nil {
		t.Fatalf("越界形状的名字整批退回了：%v", err)
	}
	if res.Written[0] != UploadDirName+"/escape.md" {
		t.Errorf("落盘点名 = %q，期望收进子目录里", res.Written[0])
	}
	if _, err := os.Stat(filepath.Join(dir, "escape.md")); !os.IsNotExist(err) {
		t.Errorf("净化后的文件落到了源目录根上（err=%v）：它会被下一次扫描当成用户自己的那一篇", err)
	}
	readUpload(t, dir, "escape.md")
}

// TestIngestUploadSameNameOverwritesWithoutDoublingVectors 同名二次上传＝覆盖那一篇，
// 不许多出一篇台账、更不许向量翻倍（口径 1「先删旧向量再写新的」在上传这一侧的落点）。
func TestIngestUploadSameNameOverwritesWithoutDoublingVectors(t *testing.T) {
	dir := t.TempDir()
	svc, _, st, _ := newIngestService(t, ingestConfig())
	ctx := context.Background()

	first, err := svc.IngestUploadAt(ctx, "w1", "文档库", dir, "", []UploadedFile{up("同一篇.md", para("旧", 4))})
	if err != nil {
		t.Fatal(err)
	}
	if first.Ingest.Chunks == 0 {
		t.Fatal("首轮一个块都没写：后面那些判据就全是空的")
	}
	newContent := para("新", 2)

	second, err := svc.IngestUploadAt(ctx, "w1", "文档库", dir, "", []UploadedFile{up("同一篇.md", newContent)})
	if err != nil {
		t.Fatal(err)
	}
	if second.Ingest.Added != 0 || second.Ingest.Updated != 1 {
		t.Errorf("重传同名 = 新 %d/改 %d，期望 0/1（内容变了应当是重灌那一篇，而不是多出一篇）",
			second.Ingest.Added, second.Ingest.Updated)
	}
	if second.Base.DocCount != first.Base.DocCount {
		t.Errorf("台账篇数从 %d 涨到 %d：同名没覆盖成另一篇的账", first.Base.DocCount, second.Base.DocCount)
	}
	if st.pointCount() != second.Ingest.Chunks {
		t.Errorf("向量库点数 %d 与本轮写入 %d 不符：旧那一篇的尾部块没被删掉，会继续被召回",
			st.pointCount(), second.Ingest.Chunks)
	}
	// 旧内容一块都不该留在库里（只看点数对不上是不够的：块数恰好相同时点数是平的）。
	for _, txt := range st.texts() {
		if strings.Contains(txt, "旧") {
			t.Errorf("库里还留着旧那一篇的块：%s", txt)
		}
	}
	if got := readUpload(t, dir, "同一篇.md"); got != newContent {
		t.Errorf("落盘的还是旧内容：%q", got)
	}
}

func TestIngestUploadUnavailableWritesNothing(t *testing.T) {
	dir := t.TempDir()
	// 台账缺失＝整域不可用。这一步必须排在落盘之前：先写再失败的话，用户重试一次就叠一份，
	// 而界面上那次的样子是「传上去了但没索引」。
	svc := NewService(ingestConfig(), nil)

	_, err := svc.IngestUploadAt(context.Background(), "w1", "文档库", dir, "",
		[]UploadedFile{up("甲.md", para("甲", 1))})
	if !IsUnavailable(err) {
		t.Errorf("错误 %v 不是「环境未就位」类型", err)
	}
	if err != nil && !strings.Contains(err.Error(), "台账") {
		t.Errorf("不可用的那句没说明为什么：%s", err)
	}
	assertNothingWritten(t, dir)
}

// TestIngestUploadKeepsWrittenFilesWhenIngestFails 落盘排在入库之前，且入库失败不回滚：
// 已经写下的文件是用户放进目录的真东西，下一次增量会正常收进它。
func TestIngestUploadKeepsWrittenFilesWhenIngestFails(t *testing.T) {
	dir := t.TempDir()
	e, st := newFakeEmbedder(8), newFakeStore()
	st.ensureErr = errors.New("集合建不出来")
	withEmbedders(t, func(Config) Embedder { return e })
	withStores(t, func(Config) (VectorStore, error) { return st, nil })
	svc := NewService(ingestConfig(), newTestMeta(t))

	_, err := svc.IngestUploadAt(context.Background(), "w1", "文档库", dir, "",
		[]UploadedFile{up("甲.md", para("甲", 2))})
	if err == nil {
		t.Fatal("向量库建集合失败却被当成一次成功的上传")
	}
	if got := readUpload(t, dir, "甲.md"); !strings.HasPrefix(got, "甲") {
		t.Errorf("入库失败后回滚掉了用户上传的文件：%q", got)
	}
	// 下一次（环境修好之后）要能正常收进：失败留下的不是垃圾，而是一篇待灌的文档。
	st.ensureErr = nil
	res, err := svc.IngestUploadAt(context.Background(), "w1", "文档库", dir, "",
		[]UploadedFile{up("乙.txt", para("乙", 1))})
	if err != nil {
		t.Fatalf("第二次入库失败: %v", err)
	}
	if res.Ingest.Scanned != 2 || res.Ingest.Added != 2 {
		t.Errorf("第二次账面 = 扫 %d/新 %d，期望 2/2（上一次留下的那篇必须被收进来）",
			res.Ingest.Scanned, res.Ingest.Added)
	}
}

func TestIngestUploadNilServiceAndEmptyBatch(t *testing.T) {
	var s *Service
	if _, _, err := s.IngestAt(context.Background(), "w1", "文档库", ".", ""); !IsUnavailable(err) {
		t.Errorf("未装配句柄的 IngestAt 错误 %v 不是「环境未就位」（nil 接收者必须报死而不是崩）", err)
	}
	if _, err := s.IngestUploadAt(context.Background(), "w1", "文档库", ".", "", nil); !IsUnavailable(err) {
		t.Errorf("未装配句柄的 IngestUploadAt 错误 %v 不是「环境未就位」", err)
	}
	if exts, maxBytes := s.UploadPolicy(); len(exts) == 0 || maxBytes <= 0 {
		t.Errorf("未装配句柄的上传口径给出了空读数（exts=%v maxBytes=%d）：面板会拦掉所有文件", exts, maxBytes)
	}

	dir := t.TempDir()
	svc, _, _, _ := newIngestService(t, ingestConfig())
	_, emptyErr := svc.IngestUploadAt(context.Background(), "w1", "文档库", dir, "", nil)
	if emptyErr == nil || !strings.Contains(emptyErr.Error(), "没有收到任何文件") {
		t.Errorf("空批次的报错 = %v，期望点名「没有收到任何文件」", emptyErr)
	}
	mustRejectedUpload(t, emptyErr)
	assertNothingWritten(t, dir)

	// 源目录不存在时也要在落盘之前退回。
	_, badDir := svc.IngestUploadAt(context.Background(), "w1", "文档库",
		filepath.Join(dir, "并不存在"), "", []UploadedFile{up("甲.md", "x")})
	if badDir == nil {
		t.Error("源目录读不到却继续往下走了")
	} else {
		mustRejectedUpload(t, badDir)
	}
	assertNothingWritten(t, dir)
}

// TestUploadPolicyIsSingleSourceFromConfig 上传认哪些扩展名、单篇上限多少，都只从 Config 抄：
// 面板那边抄一份出厂清单就是第二个出处，症状是「改了配置，界面上还按旧清单拦人」。
func TestUploadPolicyIsSingleSourceFromConfig(t *testing.T) {
	cfg := ingestConfig()
	cfg.IncludeExts = []string{"md", ".PDF", " md ", ".", "", "  .docx  "}
	cfg.MaxFileBytes = 0
	svc := NewService(cfg, nil)

	exts, maxBytes := svc.UploadPolicy()
	if got := strings.Join(exts, ","); got != ".md,.pdf,.docx" {
		t.Errorf("归一化后的清单 = %q，期望小写、含点、去重、丢掉那枚光点", got)
	}
	if maxBytes != DefaultConfig().MaxFileBytes {
		t.Errorf("上限 0 时读数 = %d，期望回落出厂值 %d（0 会把每一份上传都判成超限）", maxBytes, DefaultConfig().MaxFileBytes)
	}

	cfg.MaxFileBytes = 4096
	if _, maxBytes := NewService(cfg, nil).UploadPolicy(); maxBytes != 4096 {
		t.Errorf("配置给了 4096 却读出 %d：旋钮没接到上传这一侧", maxBytes)
	}

	// 清单真的生效：改窄之后，原先收得下的 .txt 要被整批退回。
	withEmbedders(t, func(Config) Embedder { return newFakeEmbedder(8) })
	withStores(t, func(Config) (VectorStore, error) { return newFakeStore(), nil })
	dir := t.TempDir()
	narrow := ingestConfig()
	narrow.IncludeExts = []string{".md"}
	svc2 := NewService(narrow, newTestMeta(t))
	_, narrowErr := svc2.IngestUploadAt(context.Background(), "w1", "文档库", dir, "",
		[]UploadedFile{up("甲.txt", "x")})
	if narrowErr == nil || !strings.Contains(narrowErr.Error(), ".md") {
		t.Errorf("白名单改窄后 .txt 仍被收下（err=%v）：上传侧没在认这份配置", narrowErr)
	} else {
		mustRejectedUpload(t, narrowErr)
	}
	assertNothingWritten(t, dir)
}

// TestIngestAtAndUploadHonorsServerURLOverride 是「第七枚旋钮的写侧」那半条链的正身：
// 面板灌进去的向量必须落在节点检索打的那台上。只换句柄名字而不换实例，症状是零召回。
func TestIngestAtAndUploadHonorsServerURLOverride(t *testing.T) {
	ctx := context.Background()
	svc, _, stores, m := newAddressedService(t, ingestConfig())
	dir := t.TempDir()
	writeFile(t, dir, "own.md", para("存量", 2))

	base, res, err := svc.IngestAt(ctx, "w1", "文档库", dir, addrA)
	if err != nil {
		t.Fatalf("首轮入库失败: %v", err)
	}
	stA, ok := stores[addrA]
	if !ok || stA.pointCount() != res.Chunks || res.Chunks == 0 {
		t.Fatalf("首轮没落进默认那台（写 %d 点，A 台是否存在=%v）", res.Chunks, ok)
	}

	res2, err := svc.IngestUploadAt(ctx, "w1", "文档库", dir, addrB, []UploadedFile{up("甲.md", para("甲", 2))})
	if err != nil {
		t.Fatalf("带地址覆写的上传失败: %v", err)
	}
	stB, ok := stores[addrB]
	if !ok {
		t.Fatalf("覆写地址那台压根没被构造：At 只换了句柄的名字，向量仍落在旧的一台上（症状是节点检索零召回）")
	}
	if stB.pointCount() != res2.Ingest.Chunks {
		t.Errorf("覆写地址那台上是 %d 点，本轮写了 %d 点：落点与覆写不符", stB.pointCount(), res2.Ingest.Chunks)
	}
	if stA.pointCount() != res.Chunks {
		t.Errorf("覆写之后默认那台的点数从 %d 变成 %d：一次改地址的上传动到了另一台",
			res.Chunks, stA.pointCount())
	}
	if got := getBase(t, m, base.ID).ServerURL; got != addrB {
		t.Errorf("台账 server_url = %q，期望覆写后的 %q（写侧盖章与向量落点必须同一台）", got, addrB)
	}
	// 换机那一句要看得见：用户得知道「什么都没改却重嵌了一片」是因为换了台 server。
	if res2.Ingest.FromServerURL != addrA {
		t.Errorf("FromServerURL = %q，期望旧地址 %q", res2.Ingest.FromServerURL, addrA)
	}

	// 覆写留空＝用全机默认，且退回的是同一个句柄（不派生第二份连接池）。
	if got := svc.At(addrA); got != svc {
		t.Error("覆写成默认地址时派生了第二份句柄")
	}
}

// TestIsWinReservedBase 保留名那张表逐枚量：正例覆盖四种在野形状（带点、不带点、大写、点前带空格），
// 负例专门挑「算术判据最容易误伤」的那些——COM10、LPT0、com（缺数字）、null（比 NUL 多一个 l）、
// communication（以 com 起头）。这一格与平台无关，纯字符串逻辑，任何宿主上都必须跑得动。
func TestIsWinReservedBase(t *testing.T) {
	for _, name := range []string{
		"nul.md", "NUL", "nul .md", "con.txt", "PRN", "aux.log", "com1.md", "COM9.docx",
		"lpt1.txt", "LPT9", "CLOCK$", "nul.md.bak", // 第一个点前的基名是 nul → 仍算保留
	} {
		if !isWinReservedBase(name) {
			t.Errorf("%q 该判成保留设备名", name)
		}
	}
	for _, name := range []string{
		"ok.md", "com.md", "com", "com10.md", "COM0.md", "lpt0.md", "lpt10.md", "null.md",
		"communication.md", "nulu.md", "con1.md", "aux1.md", "clock.md", "", ".md", "首篇.md",
	} {
		if isWinReservedBase(name) {
			t.Errorf("%q 不该判成保留设备名（那是用户正常能传的文件）", name)
		}
	}
}

// TestSafeUploadNameWinReservedGate 平台开关这一头必须两头都有牙：
//   - Windows 上：nul 这一族报错（写它「成功却没落盘」，是本域唯一的静默丢内容）。
//   - 非 Windows 上：同样的名字照收——它们是合法 POSIX 文件名，无条件拦就是断了 mac/Linux 的上传。
//
// 报错之外还要验它真的走到「整批退回、一份不落盘」那条出口：只断 SafeUploadName 的返回值，
// 抓不到「错误类型掉了 IsRejectedUpload 那一档」——那会让一次改名就能救的失败报成 500。
func TestSafeUploadNameWinReservedGate(t *testing.T) {
	onWin := runtime.GOOS == "windows"
	for _, name := range []string{"nul.md", "COM1.txt", "con", "lpt3.docx"} {
		_, err := SafeUploadName(name)
		if onWin {
			if err == nil {
				t.Errorf("Windows 上保留设备名 %q 竟然收下了：写它会送进空设备、内容丢失而面板报成功", name)
			}
			continue
		}
		if err != nil {
			t.Errorf("非 Windows 上 %q 被拦了（%v）：那是合法 POSIX 文件名，拦它就是断了 mac/Linux 用户的正常上传", name, err)
		}
	}
	// 合法名两档平台上都必须能过（证明这一拦只针对保留名，没有顺手改坏正常净化）。
	if got, err := SafeUploadName("正常文档.md"); err != nil || got != "正常文档.md" {
		t.Errorf("正常名在 %s 上被拒：%q %v", runtime.GOOS, got, err)
	}

	if !onWin {
		return
	}
	dir := t.TempDir()
	svc, _, _, _ := newIngestService(t, ingestConfig())
	_, err := svc.IngestUploadAt(context.Background(), "w1", "文档库", dir, "",
		[]UploadedFile{up("正常的.md", para("甲", 1)), up("nul.md", para("乙", 1))})
	if err == nil {
		t.Fatal("混进一枚保留设备名却整批收下了")
	}
	mustRejectedUpload(t, err)
	if !strings.Contains(err.Error(), "保留设备名") {
		t.Errorf("退回的那句没点名是保留设备名（用户不知道该改文件名）：%s", err)
	}
	assertNothingWritten(t, dir)
}
