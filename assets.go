package main

import "embed"

// embeddedFS 将前端模板、静态样式交互脚本与 SQLite 建表/种子脚本打入单文件可执行程序，
// 保障 Linux 与 Windows 任意工作目录下均可零外部文件依赖独立运行。
//
//go:embed templates/*.html static/* db/schema.sql db/seed_dev.sql
var embeddedFS embed.FS
