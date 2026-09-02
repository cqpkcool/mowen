// mcp_mock_server 是一个零依赖的最小 MCP stdio 服务器，仅用于端到端验证
// mowen-go 的 mcp 模块（DefaultMcpClient / StdioTransport / McpRegistry）能否
// 真实连接、拉取工具清单、并在一次对话中经由 Agent 的 ToolRegistry 被调用。
//
// 协议：逐行 JSON-RPC 2.0。实现方法：
//   - initialize       -> 返回 protocolVersion / capabilities / serverInfo
//   - notifications/*  -> 通知（无 id），不回响应
//   - tools/list       -> 返回单个工具 mcp_echo（回显文本）
//   - tools/call       -> 回显 arguments.text
//   - 其它（ping/exit）-> 空 result（exit 时退出进程）
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type rpcMessage struct {
	Jsonrpc string      `json:"jsonrpc"`
	ID      interface{} `json:"id"`
	Method  string      `json:"method"`
	Params  interface{} `json:"params"`
}

func main() {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 4*1024*1024), 4*1024*1024)
	out := bufio.NewWriter(os.Stdout)

	for in.Scan() {
		line := strings.TrimSpace(in.Text())
		if line == "" {
			continue
		}
		var m rpcMessage
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			continue
		}
		if m.Method == "" {
			continue
		}
		// 通知（无 id，如 notifications/initialized）不回响应
		if m.ID == nil {
			continue
		}

		var result interface{}
		switch m.Method {
		case "initialize":
			result = map[string]interface{}{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}},
				"serverInfo":      map[string]interface{}{"name": "mock-mcp-server", "version": "1.0.0"},
			}
		case "tools/list":
			result = map[string]interface{}{
				"tools": []interface{}{
					map[string]interface{}{
						"name":        "mcp_echo",
						"title":       "MCP Echo",
						"description": "回显传入的文本。用于验证 MCP 工具调用链路是否打通。",
						"inputSchema": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"text": map[string]interface{}{"type": "string", "description": "要回显的文本"},
							},
							"required": []interface{}{"text"},
						},
					},
				},
			}
		case "tools/call":
			result = handleCall(m.Params)
		default:
			result = map[string]interface{}{}
		}

		resp := map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      m.ID,
			"result":  result,
		}
		b, err := json.Marshal(resp)
		if err != nil {
			continue
		}
		fmt.Fprintln(out, string(b))
		out.Flush()
		if m.Method == "exit" {
			break
		}
	}
}

func handleCall(params interface{}) interface{} {
	text := ""
	if p, ok := params.(map[string]interface{}); ok {
		if args, ok := p["arguments"].(map[string]interface{}); ok {
			if t, ok := args["text"].(string); ok {
				text = t
			}
		}
	}
	return map[string]interface{}{
		"content": []interface{}{
			map[string]interface{}{"type": "text", "text": "echo: " + text},
		},
		"isError": false,
	}
}
