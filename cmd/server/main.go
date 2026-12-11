package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/joho/godotenv"
	"github.com/qwerty7415963/go_be_arbitrage/internal/app"
	"github.com/qwerty7415963/go_be_arbitrage/internal/auth"
	"github.com/qwerty7415963/go_be_arbitrage/internal/config"
	"github.com/qwerty7415963/go_be_arbitrage/internal/copytrade"
	"github.com/qwerty7415963/go_be_arbitrage/internal/database"
	"github.com/qwerty7415963/go_be_arbitrage/internal/i18n"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"

	_ "github.com/qwerty7415963/go_be_arbitrage/docs"
)

// @title           Arbitrage Platform API
// @version         1.0
// @description     Backend API for arbitrage trading platform

// @contact.name   API Support
// @contact.email  support@arbitrage.com

// @license.name  Apache 2.0
// @license.url   http://www.apache.org/licenses/LICENSE-2.0.html

// @host      localhost:8080
// @BasePath  /

// @schemes  http https

// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and JWT token
func main() {
	_ = godotenv.Load()

	cfg, err := config.Load()
	if err != nil {
		panic(err)
	}

	if err := i18n.Load(); err != nil {
		panic(err)
	}

	// Subcommand: migrate (see internal/database/migrate.go for usage)
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		msg, err := database.RunMigrate(cfg.PostgresURL(), os.Args[2:])
		if msg != "" {
			fmt.Println(msg)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "migrate:", err)
			os.Exit(1)
		}
		return
	}

	// Subcommand: copy-cutover (D1 one-time data cutover; -apply to write)
	if len(os.Args) > 1 && os.Args[1] == "copy-cutover" {
		apply := false
		for _, arg := range os.Args[2:] {
			if arg == "-apply" || arg == "--apply" {
				apply = true
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		db, err := database.New(ctx, cfg.Database)
		if err != nil {
			fmt.Fprintln(os.Stderr, "db:", err)
			os.Exit(1)
		}
		defer db.Close()
		report, err := copytrade.RunCutover(ctx, db.Pool(), apply)
		if err != nil {
			fmt.Fprintln(os.Stderr, "copy-cutover:", err)
			os.Exit(1)
		}
		out, _ := json.MarshalIndent(report, "", "  ")
		fmt.Println(string(out))
		return
	}

	// Subcommand: admin reset-password
	if len(os.Args) > 2 && os.Args[1] == "admin" && os.Args[2] == "reset-password" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		db, err := database.New(ctx, cfg.Database)
		if err != nil {
			fmt.Fprintln(os.Stderr, "db:", err)
			os.Exit(1)
		}
		defer db.Close()
		authRepo := auth.NewRepository(db.Pool())
		authSvc := auth.NewService(&cfg.Auth, authRepo)
		if err := authSvc.ResetAdminPassword(ctx, cfg.Auth.AdminEmail, cfg.Auth.AdminPassword); err != nil {
			fmt.Fprintln(os.Stderr, "reset-password:", err)
			os.Exit(1)
		}
		fmt.Println("admin password reset")
		return
	}

	// Subcommand: trader backfill-incremental-state
	if len(os.Args) > 2 && os.Args[1] == "trader" && os.Args[2] == "backfill-incremental-state" {
		fs := flag.NewFlagSet("backfill-incremental-state", flag.ExitOnError)
		batchSize := fs.Int("batch-size", 100, "batch size")
		workers := fs.Int("workers", 1, "workers")
		_ = fs.Parse(os.Args[3:])
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		db, err := database.New(ctx, cfg.Database)
		if err != nil {
			fmt.Fprintln(os.Stderr, "db:", err)
			os.Exit(1)
		}
		defer db.Close()
		repo := trader.NewRepository(db.Pool())
		if err := trader.BackfillIncrementalState(ctx, repo, *batchSize, *workers); err != nil {
			fmt.Fprintln(os.Stderr, "backfill:", err)
			os.Exit(1)
		}
		fmt.Println("backfill complete")
		return
	}

	application, err := app.New(cfg)
	if err != nil {
		panic(err)
	}

	if err := application.Run(); err != nil {
		os.Exit(1)
	}
}
