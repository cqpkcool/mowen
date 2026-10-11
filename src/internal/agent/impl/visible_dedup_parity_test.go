package impl

// 第 9 轮（问法：这一轮的回答里混进了旧东西吗）· P1-E 的**行为判据**。
//
// 「可见」这个词在本文件里有两个求和者：
//   · visibleSize —— 参与召回缓存键（visLen/4096 那一档）；
//   · visibleBlob —— 真正交给 Recall 去做去重的那一份文本。
// 它们对「什么算可见」的字段集合**不一样**：前者把 tool 调用的 Arguments 算进体量，
// 后者根本不看 Arguments。于是两个方向同时错：
//   ① 参数一涨，键就变 ⇒ 白花一次「拼几十万字符 + 整轮打分」，而重算出来的去重集里仍然没有那段参数；
//   ② 模型自己在 edit_file/write_file 参数里逐字写出去的那一段（正是副仓里存着的那份原文），
//      在去重集里永远看不见 ⇒ [召回记忆] 把上下文里已经躺着的内容再抄一遍。
//      用户看到的是：上下文里同一段文字出现两遍、用量条虚高，而调小「召回条数」也减不掉——
//      因为问题不在条数，在「谁算可见」。
//
// 三档各判一次，切法刻意是「同一条副仓原文、同一个提问，只换它躺在消息的哪个字段里」：
//   不可见档 → 必须注入（证明这块判据不是空转）；
//   在 Content 档 → 必须不注入（今天就这样，它是另两档的参照系）；
//   在 Arguments 档 → 必须不注入（今天偏红：这一档就是本条缺陷）。
// 每一档都用**独立会话**的夹具：sessionRecall 的缓存键里带 visLen 分桶，同会话跑多档会把
// 「缓存命中」和「去重生效」混成一团，红的时候归不了因。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// visibleParaphrase 副仓里那条原文。做成单行、无首尾空白：bestSnippets 的短文档分支会把整条
// 原文当一个片段，去重就是拿它做 strings.Contains(visible, 片段) 的判定，跨字段比较时不受换行干扰。
const visibleParaphrase = "elastic 集群 health 检查失败：curl http://10.2.4.8:9200/_cluster/health 报 connection refused，端口 9200 未被监听"

// visibleParaphraseNeedle 只可能出现在**召回块**里的那半句原文。
// 别用 10.2.4.8:9200 这种实体串：锚点块的「关键实体」列表里就有它，那样「不可见档必须注入」
// 会靠锚点块蒙绿，另两档的绿也就没有意义（第 7 轮那条「判据不许空转」在这里的形状）。
const visibleParaphraseNeedle = "端口 9200 未被监听"

const visibleParaphraseQuery = "elastic 集群 health 为什么 connection refused"

// runVisibleRound 在一个全新会话里跑一轮注入：副仓先躺一条原文，再按 where 指定的字段
// （"" = 哪都不放）把那段原文放进消息，返回拼好的记忆块文本。
func runVisibleRound(t *testing.T, tag, where string) string {
	t.Helper()
	a, probe := newArchiveProbeAgent(t, tag)
	a.conversationDao.AppendArchive(archRow(probe.sid, visibleParaphrase, "10.2.4.8:9200 elastic"))

	msgs := []model.ChatMessage{{Role: model.RoleUser, Content: visibleParaphraseQuery}}
	switch where {
	case "":
	case "content":
		msgs = append(msgs, model.ChatMessage{Role: model.RoleAssistant, Content: visibleParaphrase})
	case "args":
		msgs = append(msgs, model.ChatMessage{
			Role:    model.RoleAssistant,
			Content: "我来改一下这个配置",
			ToolCalls: []model.ToolCall{{
				ID:        "call-edit",
				Name:      "edit_file",
				Arguments: `{"path":"a.yml","old_string":"` + visibleParaphrase + `"}`,
			}},
		})
	default:
		t.Fatalf("未知的档位 %q", where)
	}
	// 提问仍是最后一条 user 消息：lastUserText 取的就是它，这样三档之间只有「原文藏在哪」这一个变量。
	msgs = append(msgs, model.ChatMessage{Role: model.RoleUser, Content: visibleParaphraseQuery})
	return joinMemoryBlocks(a.buildMemoryMessages(probe.sid, msgs, a.config, nil))
}

// recallOnly 只取 [召回记忆] 那一段。三档比对必须切到这一段：
// 锚点块也带实体清单，整块比对会让「该注入的档」靠锚点蒙绿（本文件第一轮实测就撞在这上面）。
func recallOnly(block string) string {
	i := strings.Index(block, buildmessage.BlockRecall)
	if i < 0 {
		return ""
	}
	return block[i:]
}

func TestVisibleDedup_CoversEveryFieldThatSizeCounts(t *testing.T) {
	t.Run("不可见时必须注入", func(t *testing.T) {
		recall := recallOnly(runVisibleRound(t, "v9-invisible", ""))
		if !strings.Contains(recall, visibleParaphraseNeedle) {
			t.Fatalf("副仓里的原文没被注入（提问与实体都对得上）：判据本身在空转，另两档的绿就没有意义\n召回块=%q", recall)
		}
	})
	t.Run("已在 Content 里就必须不注入", func(t *testing.T) {
		recall := recallOnly(runVisibleRound(t, "v9-in-content", "content"))
		if strings.Contains(recall, visibleParaphraseNeedle) {
			t.Fatalf("上下文 Content 里逐字躺着这段，召回块还是把它抄了一遍（去重集没吃到它）：\n召回块=%q", recall)
		}
	})
	t.Run("只在 tool 调用参数里也必须不注入", func(t *testing.T) {
		recall := recallOnly(runVisibleRound(t, "v9-in-args", "args"))
		if strings.Contains(recall, visibleParaphraseNeedle) {
			t.Fatalf("这段原文模型已经自己在 edit_file 的参数里逐字写出去了（=窗口里可见），" +
				"召回块却把它当没出现过又抄一遍：可见集合的两份定义分叉了\n召回块=%q", recall)
		}
	})
}
