package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"online-quiz-wrongbook/internal/dao"
	"online-quiz-wrongbook/internal/handler"
	"online-quiz-wrongbook/internal/mcp"
	"online-quiz-wrongbook/internal/model"
	"online-quiz-wrongbook/internal/service"
)

// ============================================================================
// M01（C01）：应用启动入口、命令行参数解析、结构化日志、优雅停机与依赖装配
// 严格采用 embed.FS 内嵌资产与 filepath.Join，支持 Linux 与 Windows 任意目录单文件启动。
// ============================================================================

func main() {
	mode := flag.String("mode", model.RunModeRelease, "运行模式：dev（每次清空重建并灌入测试种子）或 release（持久化运行）")
	addr := flag.String("addr", ":8080", "HTTP 服务监听地址（如 :8080 或 127.0.0.1:8080）")
	initAdmin := flag.String("init-admin", "", "release 空库冷启动初始管理员账号，格式为 <用户名>:<口令>")
	dbOverride := flag.String("db", "", "可选：覆盖默认 SQLite 数据库文件路径")
	flag.Parse()

	runMode := strings.ToLower(strings.TrimSpace(*mode))
	if runMode != model.RunModeDev && runMode != model.RunModeRelease {
		slog.Error("无效运行模式，仅支持 dev 或 release", slog.String("mode", *mode))
		os.Exit(1)
	}

	logger := initLogger(runMode)
	slog.SetDefault(logger)

	// 1. 按运行模式初始化独立 SQLite 数据库文件与 3NF 表结构
	db, err := openModeDatabase(runMode, *dbOverride)
	if err != nil {
		logger.Error("数据库初始化失败", slog.String("err", err.Error()))
		os.Exit(1)
	}

	// 2. 启动全局信号上下文（SIGINT / SIGTERM），管理后台会话清理与 HTTP 优雅停机
	rootCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	store := dao.NewSQLiteStore(db)
	sessionStore := service.NewSessionStore()
	sessionStore.StartCleanup(rootCtx, 10*time.Minute)

	authSvc := service.NewAuthService(store, sessionStore)
	quizSvc := service.NewQuizService(store)

	// 3. 发布模式（release）执行无阻塞管理员冷启动检测，防止空库上线被陌生人抢注管理员
	if runMode == model.RunModeRelease {
		created, adminUser, adminPwd, err := authSvc.EnsureInitialAdmin(*initAdmin)
		if err != nil {
			logger.Error("初始管理员冷启动失败", slog.String("err", err.Error()))
			os.Exit(1)
		}
		if created {
			logger.Info("冷启动已完成初始管理员创建（请妥善保存初始口令，后续重启自动跳过）",
				slog.String("username", adminUser),
				slog.String("initial_password", adminPwd),
			)
		}
	}

	// 4. 从内嵌 embed.FS 预解析全部 HTML 模板并挂载静态样式/脚本子文件系统
	tplFS, err := fs.Sub(embeddedFS, "templates")
	if err != nil {
		logger.Error("读取内嵌模板目录失败", slog.String("err", err.Error()))
		os.Exit(1)
	}
	templates, err := handler.LoadTemplatesFS(tplFS)
	if err != nil {
		logger.Error("加载网页模板失败", slog.String("err", err.Error()))
		os.Exit(1)
	}
	staticFS, err := fs.Sub(embeddedFS, "static")
	if err != nil {
		logger.Error("读取内嵌静态资源目录失败", slog.String("err", err.Error()))
		os.Exit(1)
	}

	mcpSrv := mcp.NewServer(authSvc, quizSvc)
	webHandler := handler.NewHandler(
		authSvc,
		quizSvc,
		mcpSrv,
		templates,
		handler.WithLogger(logger),
		handler.WithStaticFS(staticFS),
		handler.WithDevMode(runMode == model.RunModeDev),
		handler.WithDBPinger(db),
	)

	srv := &http.Server{
		Addr:              *addr,
		Handler:           webHandler.Routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MB
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("《在线公开题库与个人错题刷题系统》已启动",
			slog.String("mode", runMode),
			slog.String("addr", *addr),
		)
		if serveErr := srv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	select {
	case serveErr := <-errCh:
		if serveErr != nil {
			logger.Error("HTTP 服务异常退出", slog.String("err", serveErr.Error()))
			_ = db.Close()
			os.Exit(1)
		}
	case <-rootCtx.Done():
		logger.Info("收到退出信号，开始优雅停机...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("HTTP 优雅停机超时，强制关闭", slog.String("err", err.Error()))
		}
		_, _ = db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
		if err := db.Close(); err != nil {
			logger.Error("关闭 SQLite 连接失败", slog.String("err", err.Error()))
		} else {
			logger.Info("服务与 SQLite 存储已安全关闭")
		}
	}
}

func initLogger(runMode string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	if runMode == model.RunModeDev {
		return slog.New(slog.NewTextHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, opts))
}

// openModeDatabase 根据 dev / release 模式分别打开对应数据库并执行内嵌 DDL 与种子初始化。
func openModeDatabase(runMode, dbOverride string) (*sql.DB, error) {
	dbPath := dbOverride
	if dbPath == "" {
		if runMode == model.RunModeDev {
			dbPath = filepath.Join("data", "dev.db")
		} else {
			dbPath = filepath.Join("data", "release.db")
		}
	}

	if runMode == model.RunModeDev && dbPath != ":memory:" {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			_ = os.Remove(dbPath + suffix)
		}
	}

	schemaSQL, err := readAssetOrFile(filepath.Join("db", "schema.sql"), "db/schema.sql")
	if err != nil {
		return nil, err
	}
	db, err := dao.OpenAndInitSQL(dbPath, schemaSQL)
	if err != nil {
		return nil, err
	}

	if runMode == model.RunModeDev {
		seedSQL, err := readAssetOrFile(filepath.Join("db", "seed_dev.sql"), "db/seed_dev.sql")
		if err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("读取开发测试种子失败: %w", err)
		}
		if err := dao.ExecSQLString(db, seedSQL); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("加载开发测试种子失败: %w", err)
		}
	}
	return db, nil
}

func readAssetOrFile(diskPath, embedPath string) (string, error) {
	if b, err := embeddedFS.ReadFile(embedPath); err == nil {
		return string(b), nil
	}
	b, err := os.ReadFile(diskPath)
	if err != nil {
		return "", fmt.Errorf("读取 SQL 资源 %s 失败: %w", embedPath, err)
	}
	return string(b), nil
}
