package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"math/big"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/basel-ax/lucky-cosmos/entity"
	"github.com/joho/godotenv"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	lockFilePath = "./checker.lock"
	// lockMaxAge is only a safety net: the real check is whether the PID in the lock is alive.
	lockMaxAge    = 6 * time.Hour
	bulkBatchSize = 500 // rows per bulk UPDATE
)

// prodMode is set once from the --prod flag.
var prodMode bool

func main() {
	if len(os.Args) > 1 && os.Args[1] == "stats" {
		if err := runStats(); err != nil {
			log.Printf("FATAL: %v", err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		log.Printf("FATAL: %v", err)
		os.Exit(1)
	}
}

func run() error {
	migrateFlag := flag.Bool("migrate-addresses", false, "Generate Cosmos addresses for wallets that have a mnemonic but no Cosmos address.")
	devMode := flag.Bool("dev", false, "Generate and save the address for the first wallet that needs one, then exit.")
	prodModePtr := flag.Bool("prod", false, "Write logs to ./checker.log and send a Telegram summary when done.")
	limitPtr := flag.Int("limit", 1000, "Maximum rows to process in this run (0 = no limit). Used by both commands.")
	concurrencyPtr := flag.Int("concurrency", 4, "Parallel Cosmos API requests (checker only).")
	recheckPtr := flag.String("recheck-zero-before", "",
		"Re-check wallets stored as zero before this date (YYYY-MM-DD) instead of checking new ones. For the 429 damage cleanup.")
	flag.Parse()

	prodMode = *prodModePtr
	limit := *limitPtr
	concurrency := *concurrencyPtr
	if concurrency < 1 {
		concurrency = 1
	}

	recheckBefore := time.Time{}
	if *recheckPtr != "" {
		parsed, err := time.ParseInLocation("2006-01-02", *recheckPtr, time.Local)
		if err != nil {
			return fmt.Errorf("invalid -recheck-zero-before %q, want YYYY-MM-DD: %w", *recheckPtr, err)
		}
		if parsed.After(time.Now()) {
			// Re-checked rows get a fresh balance_updated_at, which must end up past the
			// cutoff or they would stay in the queue forever.
			return fmt.Errorf("-recheck-zero-before %s is in the future; use the day the fixed version started", *recheckPtr)
		}
		recheckBefore = parsed
	}

	if prodMode {
		logFile, err := os.OpenFile("./checker.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			return fmt.Errorf("open log file: %w", err)
		}
		defer logFile.Close()
		log.SetFlags(log.LstdFlags)
		log.SetOutput(logFile)
	}

	unlock, err := acquireLock(lockFilePath)
	if err != nil {
		return err
	}
	defer unlock()

	// Load .env file for local development from the parent directory.
	// In production, environment variables should be set directly.
	if err := godotenv.Load("../.env"); err != nil {
		log.Println("No .env file found, relying on system environment variables")
	}

	dbHost := os.Getenv("DB_HOST")
	dbPort := os.Getenv("DB_PORT")
	dbUser := os.Getenv("DB_USER")
	dbPassword := os.Getenv("DB_PASSWORD")
	dbName := os.Getenv("DB_NAME")
	telegramToken := os.Getenv("TELEGRAM_APP_BOT_TOKEN")
	telegramChatID := os.Getenv("TELEGRAM_CHAT_ID")

	if dbHost == "" || dbPort == "" || dbUser == "" || dbPassword == "" || dbName == "" {
		return fmt.Errorf("database environment variables (DB_HOST, DB_PORT, DB_USER, DB_PASSWORD, DB_NAME) must be set")
	}

	dsn := fmt.Sprintf("host=%s user=%s password=%s dbname=%s port=%s sslmode=disable", dbHost, dbUser, dbPassword, dbName, dbPort)
	// Silent logger on purpose: GORM prints full UPDATE statements, including mnemonics,
	// and those alone made checker.log grow to gigabytes.
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}

	if err := db.AutoMigrate(&entity.WalletBalance{}); err != nil {
		return fmt.Errorf("migrate database schema: %w", err)
	}
	if err := ensureIndexes(db, pendingIndexes); err != nil {
		return fmt.Errorf("create pending-work indexes: %w", err)
	}
	warnMissingPrimaryKey(db)

	switch {
	case *migrateFlag:
		return migrateAddresses(db, limit, telegramToken, telegramChatID)
	case *devMode:
		return generateOneAddress(db)
	default:
		if telegramToken == "" || telegramChatID == "" {
			return fmt.Errorf("telegram environment variables (TELEGRAM_APP_BOT_TOKEN, TELEGRAM_CHAT_ID) must be set")
		}
		return checkBalances(db, limit, concurrency, recheckBefore, telegramToken, telegramChatID)
	}
}

// pendingIndexes make the two "find next batch of work" queries index scans instead of
// full scans of a multi-million-row table. They shrink as work is done.
var pendingIndexes = []string{
	`CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_wallet_pending_address ON wallet_balances (id)
		WHERE deleted_at IS NULL AND mnemonic IS NOT NULL AND mnemonic <> ''
		AND (cosmos_address IS NULL OR cosmos_address = '')`,
	`CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_wallet_pending_balance ON wallet_balances (id)
		WHERE deleted_at IS NULL AND cosmos_address IS NOT NULL AND cosmos_address <> ''
		AND (cosmos_balance IS NULL OR cosmos_balance = '')`,
}

// recheckIndexes back the -recheck-zero-before cleanup. Kept out of the normal path so the
// index can be dropped once the cleanup is done (README > Re-checking balances).
var recheckIndexes = []string{
	`CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_wallet_recheck_zero ON wallet_balances (balance_updated_at)
		WHERE cosmos_balance = '0'`,
}

// ensureIndexes is idempotent and cheap once the indexes exist.
//
// shortcut: a build killed halfway leaves an INVALID index that IF NOT EXISTS then skips
// forever; drop it by hand (DROP INDEX idx_wallet_pending_balance) if the scan stays slow.
func ensureIndexes(db *gorm.DB, statements []string) error {
	for _, stmt := range statements {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

// warnMissingPrimaryKey is a loud canary: the table is created by another service, and
// without a primary key on id every UPDATE is a sequential scan of the whole table.
func warnMissingPrimaryKey(db *gorm.DB) {
	var hasPrimaryKey bool
	err := db.Raw(`SELECT EXISTS (SELECT 1 FROM pg_index WHERE indrelid = 'wallet_balances'::regclass AND indisprimary)`).
		Scan(&hasPrimaryKey).Error
	if err != nil {
		log.Printf("WARNING: could not check for a primary key on wallet_balances: %v", err)
		return
	}
	if !hasPrimaryKey {
		log.Println("WARNING: wallet_balances has no PRIMARY KEY on id; every UPDATE scans the whole table. See README > Database Load.")
	}
}

// migrateAddresses derives an address for wallets missing one. The gaiad calls stay
// sequential because every call writes to the same test keyring.
func migrateAddresses(db *gorm.DB, limit int, botToken, chatID string) error {
	log.Printf("Starting address migration (limit: %s)...", limitDesc(limit))

	var wallets []entity.WalletBalance
	query := db.Select("id", "mnemonic").Order("id")
	if limit > 0 {
		query = query.Limit(limit)
	}
	if err := query.Find(&wallets,
		"mnemonic IS NOT NULL AND mnemonic <> '' AND (cosmos_address IS NULL OR cosmos_address = '')").Error; err != nil {
		return fmt.Errorf("fetch wallets for migration: %w", err)
	}
	log.Printf("Found %d wallets to migrate.", len(wallets))

	pairs := make([]addressPair, 0, len(wallets))
	failed := 0
	for i := range wallets {
		wallet := &wallets[i]
		if err := wallet.SetCosmosAddressFromMnemonic(); err != nil {
			log.Printf("ERROR: could not generate address for wallet ID %d: %v", wallet.ID, err)
			failed++
			continue
		}
		pairs = append(pairs, addressPair{id: wallet.ID, address: wallet.CosmosAddress})
	}

	migrated, err := bulkUpdateAddresses(db, pairs)
	if err != nil {
		return err
	}
	log.Printf("Address migration finished: %d migrated, %d failed.", migrated, failed)

	if prodMode && sendSummaryEnabled() && botToken != "" && chatID != "" {
		if err := sendTelegramNotification(botToken, chatID,
			fmt.Sprintf("✅ lucky-cosmos: %d addresses migrated", migrated)); err != nil {
			log.Printf("ERROR: failed to send migration summary: %v", err)
		}
	}
	return nil
}

// generateOneAddress is the -dev helper.
func generateOneAddress(db *gorm.DB) error {
	var wallet entity.WalletBalance
	if err := db.Where("cosmos_address = ? AND mnemonic != ?", "", "").First(&wallet).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("no wallets found that need an address generated")
		}
		return fmt.Errorf("fetch a wallet for address generation: %w", err)
	}

	log.Printf("Found wallet with ID: %d to generate address for.", wallet.ID)
	if err := wallet.SetCosmosAddressFromMnemonic(); err != nil {
		return fmt.Errorf("generate Cosmos address for wallet ID %d: %w", wallet.ID, err)
	}
	if err := db.Model(&entity.WalletBalance{}).Where("id = ?", wallet.ID).
		Updates(map[string]any{"cosmos_address": wallet.CosmosAddress}).Error; err != nil {
		return fmt.Errorf("save address for wallet ID %d: %w", wallet.ID, err)
	}

	log.Printf("Successfully generated and saved address: %s for wallet ID %d", wallet.CosmosAddress, wallet.ID)
	return nil
}

// checkBalances checks a bounded batch of wallets and writes the results with a handful of
// statements instead of one full-row UPDATE per wallet.
//
// With recheckBefore set it re-checks wallets that are already stored as zero before that
// date, instead of new ones. Those were written by versions that saved 429 responses as a
// zero balance, so they need a second look. Every write bumps balance_updated_at, which
// moves the row past the cutoff, so the queue drains and the flag can then be dropped.
func checkBalances(db *gorm.DB, limit, concurrency int, recheckBefore time.Time, botToken, chatID string) error {
	if !recheckBefore.IsZero() {
		if err := ensureIndexes(db, recheckIndexes); err != nil {
			return fmt.Errorf("create recheck index: %w", err)
		}
	}

	var wallets []entity.WalletBalance
	where := "cosmos_address IS NOT NULL AND cosmos_address <> '' AND (cosmos_balance IS NULL OR cosmos_balance = '')"
	order := "id"
	var args []any
	if !recheckBefore.IsZero() {
		where = "cosmos_balance = '0' AND balance_updated_at < ?"
		order = "balance_updated_at"
		args = append(args, recheckBefore)
	}

	query := db.Select("id", "cosmos_address").Order(order).Where(where, args...)
	if limit > 0 {
		query = query.Limit(limit)
	}
	if err := query.Find(&wallets).Error; err != nil {
		return fmt.Errorf("fetch wallets to check: %w", err)
	}
	if recheckBefore.IsZero() {
		log.Printf("Checking %d wallets (limit: %s, concurrency: %d).", len(wallets), limitDesc(limit), concurrency)
	} else {
		log.Printf("Re-checking %d wallets stored as zero before %s (limit: %s, concurrency: %d).",
			len(wallets), recheckBefore.Format("2006-01-02"), limitDesc(limit), concurrency)
	}

	type balanceResult struct {
		balance string
		err     error
	}
	results := make([]balanceResult, len(wallets))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for worker := 0; worker < concurrency; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				balance, err := CheckBalance(wallets[index].CosmosAddress)
				results[index] = balanceResult{balance: balance, err: err}
			}
		}()
	}
	for index := range wallets {
		jobs <- index
	}
	close(jobs)
	wg.Wait()

	now := time.Now()
	var zeroIDs []uint
	checked, positive, notified, failed := 0, 0, 0, 0

	for index, result := range results {
		wallet := &wallets[index]
		// Failed checks are deliberately not written: the wallet stays pending and is
		// retried next run, instead of being frozen at a fake zero balance (429s).
		if result.err != nil {
			failed++
			if failed <= 5 {
				log.Printf("ERROR: could not check balance for %s (ID %d): %v", wallet.CosmosAddress, wallet.ID, result.err)
			}
			continue
		}
		amount, ok := new(big.Int).SetString(result.balance, 10)
		if !ok {
			failed++
			log.Printf("ERROR: could not parse balance %q for wallet ID %d", result.balance, wallet.ID)
			continue
		}
		checked++

		if amount.Sign() == 0 {
			zeroIDs = append(zeroIDs, wallet.ID)
			continue
		}

		positive++
		log.Printf("SUCCESS: wallet %s (ID %d) has balance %s", wallet.CosmosAddress, wallet.ID, result.balance)
		isNotified := false
		if err := sendTelegramNotification(botToken, chatID, wallet.CosmosAddress); err != nil {
			log.Printf("ERROR: could not send notification for wallet %s (ID %d): %v", wallet.CosmosAddress, wallet.ID, err)
		} else {
			isNotified = true
			notified++
		}
		// Positive balances are rare, so a single-row UPDATE is fine here.
		if err := db.Model(&entity.WalletBalance{}).Where("id = ?", wallet.ID).Updates(map[string]any{
			"cosmos_balance":     result.balance,
			"balance_updated_at": now,
			"is_notified":        isNotified,
		}).Error; err != nil {
			log.Printf("ERROR: could not update wallet ID %d: %v", wallet.ID, err)
		}
	}

	if err := updateZeroBalances(db, zeroIDs, now); err != nil {
		return err
	}
	log.Printf("Checker finished: %d checked, %d positive, %d errors, %d rows written.",
		checked, positive, failed, len(zeroIDs)+positive)

	if prodMode {
		if sendSummaryEnabled() {
			sendSummary(botToken, chatID, fmt.Sprintf("✅ lucky-cosmos: %d checked, %d positive, %d errors", checked, positive, failed))
		} else if notified > 0 {
			sendSummary(botToken, chatID, fmt.Sprintf("✅ lucky-cosmos: %d wallets found", notified))
		}
	}
	return nil
}

// sendSummaryEnabled is false when SEND_WALLET_CNT=false; per-run summaries are
// skipped but funded-wallet notifications and the daily stats command still send.
func sendSummaryEnabled() bool {
	value := os.Getenv("SEND_WALLET_CNT")
	return value == "" || strings.EqualFold(value, "true")
}

func sendSummary(botToken, chatID, message string) {
	if err := sendTelegramNotification(botToken, chatID, message); err != nil {
		log.Printf("ERROR: could not send summary: %v", err)
	}
}

// updateZeroBalances writes every checked zero balance in bulkBatchSize statements.
func updateZeroBalances(db *gorm.DB, ids []uint, at time.Time) error {
	for start := 0; start < len(ids); start += bulkBatchSize {
		end := min(start+bulkBatchSize, len(ids))
		if err := db.Model(&entity.WalletBalance{}).Where("id IN ?", ids[start:end]).Updates(map[string]any{
			"cosmos_balance":     "0",
			"balance_updated_at": at,
		}).Error; err != nil {
			return fmt.Errorf("bulk update zero balances: %w", err)
		}
	}
	return nil
}

type addressPair struct {
	id      uint
	address string
}

// bulkUpdateAddresses writes every (id, address) pair with one statement per batch.
func bulkUpdateAddresses(db *gorm.DB, pairs []addressPair) (int, error) {
	done := 0
	for start := 0; start < len(pairs); start += bulkBatchSize {
		end := min(start+bulkBatchSize, len(pairs))
		statement, args := addressUpdateSQL(pairs[start:end])
		if err := db.Exec(statement, args...).Error; err != nil {
			return done, fmt.Errorf("bulk update addresses: %w", err)
		}
		done += end - start
	}
	return done, nil
}

// addressUpdateSQL builds one UPDATE ... FROM (VALUES ...) statement for the given pairs.
func addressUpdateSQL(pairs []addressPair) (string, []any) {
	var sql strings.Builder
	args := make([]any, 0, len(pairs)*2)
	sql.WriteString("UPDATE wallet_balances AS w SET cosmos_address = v.address, updated_at = now() FROM (VALUES ")
	for i, pair := range pairs {
		if i > 0 {
			sql.WriteString(", ")
		}
		fmt.Fprintf(&sql, "($%d::bigint, $%d::text)", len(args)+1, len(args)+2)
		args = append(args, pair.id, pair.address)
	}
	sql.WriteString(") AS v(id, address) WHERE w.id = v.id AND w.deleted_at IS NULL")
	return sql.String(), args
}

func limitDesc(limit int) string {
	if limit > 0 {
		return strconv.Itoa(limit)
	}
	return "unlimited"
}

// acquireLock returns a release function, or an error when another live run holds the lock.
// A lock left by a dead process (log.Fatal, OOM, reboot) is removed instead of blocking
// every future run, and a lock older than lockMaxAge is treated as stale.
func acquireLock(path string) (func(), error) {
	if info, err := os.Stat(path); err == nil {
		data, _ := os.ReadFile(path)
		pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
		if processAlive(pid) && time.Since(info.ModTime()) < lockMaxAge {
			return nil, fmt.Errorf("another instance is already running (pid %d); remove %s if that is wrong", pid, path)
		}
		log.Printf("Removing stale lock file %s (pid %d, modified %s)", path, pid, info.ModTime().Format(time.RFC3339))
	}
	if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0644); err != nil {
		return nil, fmt.Errorf("create lock file: %w", err)
	}
	return func() { os.Remove(path) }, nil
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = process.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}
