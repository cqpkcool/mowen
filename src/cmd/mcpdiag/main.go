package main

import (
	"fmt"
	"os"

	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/mcp"
	_ "github.com/mowen/mowen-go/src/internal/mcp/impl"
)

func main() {
	root := os.Getenv("MCPDIAG_ROOT")
	if root == "" {
		root = `D:/dev/gencode/workspace/agent/grok/mowen-go/testdata/mcp_diag2`
	}
	cfg := config.NewAiManagementConfig(root)
	p := cfg.McpDir() + `\mcp.json`
	if _, err := os.Stat(p); err != nil {
		fmt.Println("FILE MISSING:", p, err)
	} else {
		fmt.Println("FILE EXISTS:", p)
	}
	reg := mcp.Start(cfg)
	fmt.Printf("enabled=%v serverCount=%d connected=%d toolCount=%d\n",
		reg.Enabled(), reg.ServerCount(), reg.ConnectedCount(), reg.ToolCount())
	fmt.Println("=== Status() ===")
	fmt.Println(reg.Status().JSON())
}
