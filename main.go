package main

import (
	"database/sql"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"online-quiz-wrongbook/internal/dao"
	"online-quiz-wrongbook/internal/handler"
	"online-quiz-wrongbook/internal/mcp"
	"online-quiz-wrongbook/internal/model"
	"online-quiz-wrongbook/internal/service"
)

// ============================================================================
// M01（C01）：应用启动入口、命令行参数解析、双模式隔离及依赖装配
// 严格采用 filepath.Join 拼接跨平台路径，支持 Linux 与 Windows 单文件直接运行。
// ============================================================================

func main() {
	// 统一命令行标志契约：不依赖操作系统专属环境变量语法
	mode := flag.String("mode", model.RunModeRelease, "运行模式：dev（每次清空重建并灌入测试种子）或 release（持久化运行）")
	addr := flag.String("addr", ":8080", "HTTP 服务监听地址（如 :8080）")
	initAdmin := flag.String("init-admin", "", "release 空库冷启动初始管理员账号，格式为 <用户名>:<口令>")
	dbOverride := flag.String("db", "", "可选：覆盖默认 SQLite 数据库文件路径")
	flag.Parse()

	runMode := strings.ToLower(strings.TrimSpace(*mode))
	if runMode != model.RunModeDev && runMode != model.RunModeRelease {
		log.Fatalf("无效运行模式 %q，仅支持 dev 或 release", *mode)
	}

	// 按运行模式初始化独立 SQLite 数据库文件与 3NF 表结构
	db, err := openModeDatabase(runMode, *dbOverride)
	if err != nil {
		log.Fatalf("数据库初始化失败: %v", err)
	}
	defer db.Close()

	// 按依赖倒置原则自底向上装配：仓储层 -> 认证与题库服务层 -> MCP 与 Web 路由层
	store := dao.NewSQLiteStore(db)
	authSvc := service.NewAuthService(store, service.NewSessionStore())
	quizSvc := service.NewQuizService(store)

	// 发布模式（release）执行无阻塞管理员冷启动检测，防止空库上线被陌生人抢注管理员
	if runMode == model.RunModeRelease {
		created, adminUser, adminPwd, err := authSvc.EnsureInitialAdmin(*initAdmin)
		if err != nil {
			log.Fatalf("初始管理员冷启动失败: %v", err)
		}
		if created {
			log.Printf("[冷启动完成] 已自动初始化管理员账号 %q，初始口令：%s（请妥善保存，后续重启自动跳过）", adminUser, adminPwd)
		}
	}

	// 预解析全站 7 个原生 HTML5 网页模板
	templates, err := handler.LoadTemplates("templates")
	if err != nil {
		log.Fatalf("加载网页模板失败: %v", err)
	}

	mcpSrv := mcp.NewServer(authSvc, quizSvc)
	webHandler := handler.NewHandler(authSvc, quizSvc, mcpSrv, templates)

	srv := &http.Server{
		Addr:              *addr,
		Handler:           webHandler.Routes(),
		ReadHeaderTimeout: 10 * time.Second, // 防御慢速 HTTP 头部攻击（Slowloris）
	}

	log.Printf("《在线公开题库与个人错题刷题系统》已启动 [mode=%s] 监听地址 %s", runMode, *addr)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("HTTP 服务异常退出: %v", err)
	}
}

// openModeDatabase 根据 dev / release 模式分别打开对应数据库并完成 DDL/种子初始化。
func openModeDatabase(runMode, dbOverride string) (*sql.DB, error) {
	schemaPath := filepath.Join("db", "schema.sql")
	dbPath := dbOverride
	if dbPath == "" {
		if runMode == model.RunModeDev {
			dbPath = filepath.Join("data", "dev.db")
		} else {
			dbPath = filepath.Join("data", "release.db")
		}
	}

	// 开发模式（dev）每次启动清除旧测试库与 WAL 伴生文件，确保演示环境每次纯净一致
	if runMode == model.RunModeDev && dbPath != ":memory:" {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			_ = os.Remove(dbPath + suffix)
		}
	}

	db, err := dao.OpenAndInit(dbPath, schemaPath)
	if err != nil {
		return nil, err
	}

	// 开发模式建表完成后自动灌入预置管理员、测试学生、3 个科目及 12 道示例试题
	if runMode == model.RunModeDev {
		seedPath := filepath.Join("db", "seed_dev.sql")
		if err := dao.ExecSQLFile(db, seedPath); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("加载开发测试种子失败: %w", err)
		}
	}
	return db, nil
}
