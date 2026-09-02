package impl

import (
	"path/filepath"

	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/mcp"
	"github.com/mowen/mowen-go/src/internal/mcp/model"
	"github.com/mowen/mowen-go/src/internal/mcp/spi"
)

// configFile MCP 配置文件名，位于 ConfigService.McpDir() 下。对应 Java McpServers.CONFIG_FILE。
const configFile = "mcp.json"

// ConfigPath 配置文件路径 <rootDir>/mcp/mcp.json。
func ConfigPath(cfg config.ConfigService) string {
	return filepath.Join(cfg.McpDir(), configFile)
}

// Create 按配置装配注册表（不建连）。对应 Java McpServers.create(ConfigService)。
func Create(cfg config.ConfigService) mcp.Registry {
	return CreateFromFile(ConfigPath(cfg))
}

// CreateFromFile 按指定配置文件装配注册表（不建连）。对应 Java McpServers.create(Path)。
func CreateFromFile(file string) mcp.Registry {
	cfg := Load(file)
	connectTimeout := cfg.ConnectTimeoutMs()
	callTimeout := cfg.CallTimeoutMs()

	factory := func(def *model.McpServerDef, timeouts [2]int64) spi.McpClient {
		ct := timeouts[0]
		if ct <= 0 {
			ct = connectTimeout
		}
		cit := timeouts[1]
		if cit <= 0 {
			cit = callTimeout
		}
		// 按传输方式创建对应 transport（对齐 Java switch(def.kind())）
		var transport spi.McpTransport
		switch def.Kind() {
		case model.KindHttp:
			transport = NewHttpTransport(def)
		case model.KindStdio:
			transport = NewStdioTransport(def)
		}
		return NewDefaultMcpClient(def, transport, ct, cit)
	}

	return Of(cfg.Enabled(), cfg.Defs(), factory, connectTimeout, callTimeout)
}

// Start 装配并启动，失败降级为「空注册表」而非抛异常。对应 Java McpFactory.start。
func Start(cfg config.ConfigService) mcp.Registry {
	r := Create(cfg)
	r.Start()
	return r
}

// init 向 mcp 包注册具体实现，避免 mcp↔impl 循环依赖。
//
// 注意（集成点）：本包必须被引入（import _ "github.com/mowen/mowen-go/src/internal/mcp/impl"）
// 才能触发注册；否则 mcp.Create 等会降级为空注册表。web 层启动时应显式引入本包。
func init() {
	mcp.Register(mcp.NewFactoryImpl(Create, CreateFromFile, ConfigPath, Start))
}
