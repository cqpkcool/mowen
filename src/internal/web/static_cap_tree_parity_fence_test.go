package web

// 「测试工具」（能力自检弹窗）那棵树与「配置」里可用工具那棵树必须共用同一批分桶出处。
//
// 命题：同一个工具在两处落进同一个大类、同一个细分组、顶著同一个名字。
// 这条为什么会烂掉：两棵树各数一遍分组时，第二棵只要漏改一处 toolFineGroup 的拆族规则，
// 就会把 ppt_write 放回 doc_proc —— 配置页里它在「PPT 文档」，测试页里它在「文档读写」，
// 用户只能靠记工具名把两边对上。钉住「共用出处」而不是钉住「名字相同」，因为名字相同
// 是抄表抄出来的，改天表就漂了；共用出处只有一处可改。
//
// 变异验证：见仓库外台账 scratch/captreemut/run_all.py（把共用调用逐个改回自建形状，每格必须红）。

import (
	"strings"
	"testing"
)

const (
	capTreeSelftestShard = "static/split/app.js/13-capability-selftest.js"
	capTreeConfigShard   = "static/split/app.js/14c-cap-tool-tree.js"
)

// TestCapabilityTreeSharesConfigTreeBucketing 测试工具树的分桶与命名必须走 14c 那三处出处。
//
// 先整行注释剥掉再判：否则「旧口径 var g = t.group || 'misc'; 已废弃」这类说明文字会把
// 反向那条判据点红，而代码其实是对的。
func TestCapabilityTreeSharesConfigTreeBucketing(t *testing.T) {
	src := jsStripLineComments(readRepoFile(t, capTreeSelftestShard))

	for _, want := range []string{"toolFineGroup(t)", "toolTreeParentOf(", "TOOL_TREE.map(", "TOOL_TREE_GROUP_LABELS[g] || GROUP_LABELS[g]"} {
		if !strings.Contains(src, want) {
			t.Errorf("测试工具树不再走 %s：分桶/命名和配置那棵树各数一遍，同一个工具会在两处落进不同的组", want)
		}
	}
	// 旧口径必须真的没了：按原始 group 平铺是分叉的根因。
	if strings.Contains(src, "var g = t.group || 'misc';") {
		t.Error("测试工具树还在按原始 t.group 平铺分桶：细分组（doc_ppt/doc_pdf/design_ps…）会在这一处消失")
	}
	// 两级容器都得画：只画分组那一层 = 大类没了，仍是两棵树。
	for _, want := range []string{"'cap-parent'", "'cap-parent-head'", "'cap-parent-name'", "cap-parent-body-collapsed", "'cap-group'", "cap-group-body-collapsed"} {
		if !strings.Contains(src, want) {
			t.Errorf("测试工具树缺 %s：大类/分组两级容器少一级（或大类头借用了分组的类名）就和配置那棵树不是一个形状", want)
		}
	}
	// 搜索态必须两层都强制展开：只数折叠记忆的话，命中的行藏在收起的组里，
	// 用户看到「有 N 条」却一行都找不到。
	if n := strings.Count(src, "searching || !collapsed"); n < 2 {
		t.Errorf("搜索态强制展开只剩 %d 处（应 ≥2：大类与分组各一处）：命中的工具会藏在收起的大类或分组里", n)
	}
	// 叶子仍是「点一下选中去测试」的行，不是复选框：这一处的语义是选择器不是白名单编辑器。
	for _, want := range []string{"'ct-list-item'", "setAttribute('data-name', t.name)"} {
		if !strings.Contains(src, want) {
			t.Errorf("测试工具树的叶子不再产出 %s：选中一条工具去测试的那条链断了", want)
		}
	}
}

// TestCapabilityTreeFoldMemoryCoversBothLevels 折叠记忆与「全部展开」必须两层一起管。
// 只记一层的话：点「全部展开」大类仍收起（展开个寂寞），或按钮写着「全部收缩」而点了没反应。
func TestCapabilityTreeFoldMemoryCoversBothLevels(t *testing.T) {
	src := jsStripLineComments(readRepoFile(t, capTreeSelftestShard))

	if !strings.Contains(src, "var capCollapsedParents = {};") {
		t.Fatal("大类那一层的折叠记忆没了：重渲染会把用户展开的大类强行折回去")
	}
	// 判据与按钮两侧都要同时数两层，用「或」选择器。
	if n := strings.Count(src, ".cap-parent-body-collapsed, .cap-group-body-collapsed"); n < 2 {
		t.Errorf("同时数两层的折叠选择器只有 %d 处（应为 ≥2：syncCapExpandAllBtn 与展开按钮各一处）：有一处只数分组，按钮就会与实际不符", n)
	}
	if !strings.Contains(src, "capCollapsedParents[currentCapTab]") {
		t.Error("「全部展开/收缩」不写大类那一层的记忆：点完之后大类仍是收起的")
	}
}

// TestConfigToolTreeStillOwnsTheBucketing 反向那一半：配置那棵树不能把出处搬走，
// 否则这边的引用会变成运行时 undefined，而静态判据两边都还是绿的。
func TestConfigToolTreeStillOwnsTheBucketing(t *testing.T) {
	src := jsStripLineComments(readRepoFile(t, capTreeConfigShard))

	for _, want := range []string{"function toolFineGroup(it) {", "var TOOL_TREE = [", "function toolTreeParentOf(group) {", "var TOOL_TREE_GROUP_LABELS = {"} {
		if !strings.Contains(src, want) {
			t.Errorf("配置那棵树不再持有 %s：这三处是分桶与命名的唯一出处，搬走要同步改本围栏", want)
		}
	}
}
