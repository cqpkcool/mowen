// Package embed 提供 dao 层内嵌资源（schema 等），供 impl 包在初始化时加载。
package embed

import _ "embed"

// SchemaSQL 统一 schema（v4 + 迁移列），由 DataStore 初始化时执行。
//
//go:embed schema-unified.sql
var SchemaSQL string
