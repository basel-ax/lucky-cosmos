package main

import (
	"fmt"
	"log"
	"os"

	"github.com/joho/godotenv"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type projectStats struct {
	TotalWallets int64 `gorm:"column:total_wallets"`
	WithAddress  int64 `gorm:"column:with_address"`
	Checked      int64 `gorm:"column:checked"`
	WithBalance  int64 `gorm:"column:with_balance"`
}

// runStats sends a cumulative project summary to Telegram (intended for a daily cron).
func runStats() error {
	if err := godotenv.Load("../.env"); err != nil {
		log.Println("No .env file found, relying on system environment variables")
	}

	dbHost := os.Getenv("DB_HOST")
	dbPort := os.Getenv("DB_PORT")
	dbUser := os.Getenv("DB_USER")
	dbPassword := os.Getenv("DB_PASSWORD")
	dbName := os.Getenv("DB_NAME")
	botToken := os.Getenv("TELEGRAM_APP_BOT_TOKEN")
	chatID := os.Getenv("TELEGRAM_CHAT_ID")

	if dbHost == "" || dbPort == "" || dbUser == "" || dbPassword == "" || dbName == "" {
		return fmt.Errorf("database environment variables (DB_HOST, DB_PORT, DB_USER, DB_PASSWORD, DB_NAME) must be set")
	}
	if botToken == "" || chatID == "" {
		return fmt.Errorf("telegram environment variables (TELEGRAM_APP_BOT_TOKEN, TELEGRAM_CHAT_ID) must be set")
	}

	dsn := fmt.Sprintf("host=%s user=%s password=%s dbname=%s port=%s sslmode=disable", dbHost, dbUser, dbPassword, dbName, dbPort)
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}

	var stats projectStats
	if err := db.Raw(`
		SELECT
			count(*) AS total_wallets,
			count(*) FILTER (WHERE cosmos_address IS NOT NULL AND cosmos_address <> '') AS with_address,
			count(*) FILTER (WHERE cosmos_address IS NOT NULL AND cosmos_address <> '' AND cosmos_balance IS NOT NULL AND cosmos_balance <> '') AS checked,
			count(*) FILTER (WHERE cosmos_balance IS NOT NULL AND cosmos_balance <> '' AND cosmos_balance <> '0') AS with_balance
		FROM wallet_balances WHERE deleted_at IS NULL`).Scan(&stats).Error; err != nil {
		return fmt.Errorf("gather statistics: %w", err)
	}

	if err := sendTelegramNotification(botToken, chatID, formatStats(stats)); err != nil {
		return err
	}
	log.Println("Telegram notification sent successfully")
	return nil
}

func formatStats(stats projectStats) string {
	return fmt.Sprintf(`📊 LuckyCosmos Project Statistics

👛 Wallets:
• Total Wallets: %d
• With Cosmos Address: %d
• Checked: %d
• With Cosmos Balance > 0: %d`,
		stats.TotalWallets, stats.WithAddress, stats.Checked, stats.WithBalance)
}
