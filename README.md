# lucky-cosmos

This project provides a Go library to generate a Cosmos blockchain wallet address from a 12-word mnemonic phrase. It is designed to be used in applications that need to interact with the Cosmos blockchain for wallet creation and balance checking. The library also includes functionality to store wallet information in a PostgreSQL database using GORM.

> **Notice: the cron jobs were not running (found 2026-11-27)**
>
> `crontab -l` had **no active entries** for this project (checked for `swenro11` and `root`, plus `/etc/cron.d`), so **no balance check and no address migration ran after 2026-10-28 14:31**. Before that, the last checker run that completed at all was on 2026-05-18, because of the database problems described in [Database Load](#database-load).
>
> Nothing is automatic until the entries under [Recommended crontab](#recommended-crontab) are installed. After adding them, confirm with `crontab -l | grep lucky-cosmos`, and check that both `checker.log` and `migrate-addresses.log` get new lines every hour. Pending rows keep accumulating while the jobs are off.
>
> Separately, ~1.14M rows were stored as `0` while the API was rate-limiting (429), so they must be checked again: see [Re-checking balances](#re-checking-balances-stored-during-api-errors). That cleanup runs as a third, temporary cron entry.

## LuckySix
This is a part of the project. All results you can get by 3 projects.    
 - [LuckySix](https://github.com/basel-ax/luckysix)
 - [LuckyEth](https://github.com/basel-ax/lucky-eth)
 - [LuckyCosmos](https://github.com/basel-ax/lucky-cosmos)

## Features

-   Generate a Cosmos wallet address from a 12-word BIP39 mnemonic.
-   Uses an external CLI tool (`gaiad`) for address generation, removing complex Go dependencies.
-   Database integration with GORM for storing wallet data.
-   A standalone checker command to monitor wallet balances and send notifications.
-   Designed to be configured via environment variables.

## Usage

The primary entity in this library is `WalletBalance`. To generate a Cosmos address, you can create an instance of `WalletBalance`, set the `Mnemonic` field, and then call the `SetCosmosAddressFromMnemonic` method.

```go
package main

import (
	"fmt"
	"log"

	"github.com/basel-ax/lucky-cosmos/entity"
)

func main() {
	// Example mnemonic. Replace with your actual mnemonic.
	mnemonic := "guard cream sadness conduct invite crumble farm vendor index song man myth"

	wallet := &entity.WalletBalance{
		Mnemonic: mnemonic,
	}

	err := wallet.SetCosmosAddressFromMnemonic()
	if err != nil {
		log.Fatalf("Failed to generate Cosmos address: %v", err)
	}

	fmt.Printf("Generated Cosmos Address: %s\n", wallet.CosmosAddress)

	// Here you would typically save the 'wallet' object to your database.
}
```

**Note:** This usage example assumes you have the `gaiad` command-line tool (or a compatible Cosmos SDK binary) installed and available in your system's `PATH`.

[Installing Gaia](https://docs.cosmos.network/hub/v25/getting-started/installation)

### Installing gaiad for Cron Jobs

For the migrate-addresses command to work in cron jobs, `gaiad` must be available in the system PATH.

**Installation**: Download the latest release from https://github.com/cosmos/gaia/releases and extract the binary to your system:

```bash
# Download and extract (recommended v27.2.0)
wget https://github.com/cosmos/gaia/releases/download/v27.2.0/gaia-v27.2.0-linux-amd64.tar.gz
tar -xzf gaia-v27.2.0-linux-amd64.tar.gz
sudo cp gaiad /usr/local/bin/
```

After installation, verify it's available:
```bash
which gaiad
```

If you can't install system-wide, add it to PATH in your cron job:

```bash
# Example cron job with PATH to gaiad and an explicit batch size
5 * * * * cd /mnt/usb/projects/lucky-cosmos/checker && PATH=$PATH:/home/swenro11/go/bin SEND_WALLET_CNT=false ./lucky-cosmos-checker -migrate-addresses --prod --limit=2250 >> migrate-addresses.log 2>&1
```

**Note**: Cron jobs have minimal PATH. If `gaiad` is not in `/usr/local/bin`, you must add its location to PATH in the cron job (e.g., `PATH=$PATH:/home/swenro11/go/bin`).  

## Checker Command

This project includes a standalone command-line tool in the `checker` directory that performs the following actions:

1.  Connects to the PostgreSQL database.
2.  Fetches a bounded batch of `WalletBalance` records that still need work (see `-limit`).
3.  With `-migrate-addresses`: generates the `CosmosAddress` from the mnemonic for records that have none.
4.  Otherwise: checks the Cosmos balance of each wallet via the public Cosmos REST API (parallel, see `-concurrency`).
5.  If the balance is greater than zero and a notification has not been sent yet, it sends a message to the specified Telegram chat with a link to the wallet on Atomscan.
6.  Writes the results back in bulk, then marks the wallet as notified to prevent duplicate messages.

#### Telegram Topics

If your Telegram bot is in a supergroup with topics enabled, you can send notifications to a specific topic instead of the general chat. To find the message thread ID:
- Open the topic in Telegram
- Right-click on the topic name → "Copy link"
- The link will contain the thread ID (e.g., `https://t.me/c/1234567890/1` where `1` is the thread ID)
- Set this ID in your `.env` file: `TELEGRAM_TOPIC_ID=1`

### Running the Checker

To run the checker, navigate to the `checker` directory and run the `main.go` file:

```bash
cd checker
go run .
```

Make sure you have all the required environment variables set before running the command.

### Command-Line Flags

| Flag | Default | Description |
|---|---|---|
| `-limit` | `1000` | Maximum rows processed per run. Used by **both** the checker and `-migrate-addresses`. `0` means "no limit" and is not recommended for cron. |
| `-concurrency` | `4` | Parallel Cosmos API requests (checker only). Raise it only if you stop seeing `429` responses in the log. |
| `-recheck-zero-before` | off | Re-check wallets already stored as `0` before this date (`YYYY-MM-DD`) instead of checking new ones. See [Re-checking balances](#re-checking-balances-stored-during-api-errors). |
| `-prod` | `false` | Write logs to `./checker.log` and send a Telegram summary when the run finishes. |
| `-migrate-addresses` | `false` | Generate addresses for wallets that have a mnemonic but no `cosmos_address`. |
| `-dev` | `false` | Generate the address for the first pending wallet only, then exit. |

### Migrating Addresses

If you have existing wallets in your database that have a `Mnemonic` but are missing a `CosmosAddress`, you can use the `-migrate-addresses` flag to generate and save the addresses for them.

```bash
cd checker
go run . -migrate-addresses
```

This command finds wallets that need an address, generates it with `gaiad`, and writes all of them back with one bulk `UPDATE` per 500 rows.

Limit the number of addresses to migrate with `-limit`:

```bash
# Limit to 100 addresses
cd checker
go run . -migrate-addresses --limit=100
```

If `-limit` is omitted, the default is 1000 addresses. To disable the limit, use `-limit=0`.

> The old `MIGRATE_LIMIT` environment variable was removed. Use `-limit` for both commands.

**Performance**: ~0.8 seconds per wallet (one `gaiad` call). Recommended limit: 2250 (~30 min/hour).

In production mode, it also sends a Telegram notification with the number of addresses migrated (disable with `SEND_WALLET_CNT=false`, or use the daily `stats` command instead).

#### Cron Job for Address Migration

To run address migration periodically (e.g. every hour), add this to your crontab:

```bash
# 2250 addresses (~30 minutes, ~0.8 sec/wallet); starts 10 min before the checker
5 * * * * cd /mnt/usb/projects/lucky-cosmos/checker && PATH=$PATH:/home/swenro11/go/bin SEND_WALLET_CNT=false ./lucky-cosmos-checker -migrate-addresses --prod --limit=2250 >> migrate-addresses.log 2>&1
```

#### Checking Pending Rows

To check how many rows will be processed next time, run these SQL queries:

```sql
-- Check how many wallets need cosmos_address generation (migrate-addresses)
SELECT COUNT(*) as need_cosmos_address 
FROM wallet_balances 
WHERE deleted_at IS NULL 
  AND mnemonic IS NOT NULL 
  AND mnemonic != '' 
  AND (cosmos_address IS NULL OR cosmos_address = '');

-- Check how many wallets need balance check (checker)
SELECT COUNT(*) as need_balance_check
FROM wallet_balances 
WHERE deleted_at IS NULL 
  AND cosmos_address IS NOT NULL 
  AND cosmos_address != '' 
  AND (cosmos_balance IS NULL OR cosmos_balance = '');
```

### Re-checking balances stored during API errors

Versions before 2026-11-27 stored `429 Too Many Requests` responses as a balance of `0`. Those rows are indistinguishable from wallets that genuinely have no balance, so **they can only be fixed by checking them again**. On this database that is about **1.14M rows** — the whole checked set, since 429s were frequent during the period that was affected.

A re-check is a normal balance check, only the batch is taken from the rows that already hold `0`:

```bash
cd checker
./lucky-cosmos-checker -recheck-zero-before=2026-11-27 --limit=5000 --prod
```

Pass the day the fixed version started (`2026-11-27` here), **not a future date**: every re-check bumps `balance_updated_at`, and that is what moves a row out of the queue. A cutoff in the future would keep re-checking the same rows, so the program refuses it.

Track what is left (index-backed, instant):

```sql
SELECT COUNT(*) FROM wallet_balances
WHERE cosmos_balance = '0' AND balance_updated_at < '2026-11-27';
```

The queue is drained oldest-first, so it cannot stall on one bad batch. When the count reaches `0` the cleanup is done: remove the cron entry and drop the helper index.

```sql
DROP INDEX CONCURRENTLY IF EXISTS idx_wallet_recheck_zero;
```

At the measured ~12 wallets/s, 1.14M rows is ~26 hours of API time; with the hourly slot below (`-limit=5000`) it takes about 10 days.

## Configuration

This library is configured using environment variables. You can create a `.env` file in your project root or set the variables in your deployment environment.

| Variable | Description |
|---|---|
| `DB_HOST` | The hostname of the PostgreSQL database. |
| `DB_PORT` | The port of the PostgreSQL database. |
| `DB_USER` | The username for the PostgreSQL database. |
| `DB_PASSWORD` | The password for the PostgreSQL database. |
| `DB_NAME` | The name of the PostgreSQL database. |
| `TELEGRAM_APP_BOT_TOKEN` | The token for your Telegram bot, used by the checker command. |
| `TELEGRAM_CHAT_ID` | The chat ID to send notifications to. |
| `TELEGRAM_TOPIC_ID` | Optional: The message thread ID for sending notifications to a specific topic in a Telegram supergroup forum. |
| `SEND_WALLET_CNT` | Optional, default `true`: send the Telegram summary after every migration/checker run. Set to `false` to only get funded-wallet alerts, and use the daily `stats` command for one summary message per day. |

Row limits are command-line flags (`-limit`, `-concurrency`), not environment variables.

## Database Load

The checker is designed to touch the database as little as possible. Each run:

1. Reads a bounded batch of pending rows (`-limit`), selecting only `id` and the one column it needs.
2. Writes all zero balances with **one `UPDATE ... WHERE id IN (...)` per 500 rows**.
3. Writes migrated addresses with **one `UPDATE ... FROM (VALUES ...)` per 500 rows**.

Earlier versions did a full-row `UPDATE` per wallet (which also rewrote the mnemonic `TEXT` column) and had no limit, so each run loaded 100k+ pending wallets and never finished.

### Required: a primary key on `id`

This is the most important database requirement. `wallet_balances` is created by the other LuckySix services, and on a fresh install it can end up **without a primary key**:

```sql
-- Returns 0 rows when the primary key is missing.
SELECT conname FROM pg_constraint WHERE conrelid = 'wallet_balances'::regclass AND contype = 'p';
```

Without it, every `UPDATE ... WHERE id = ...` degenerates into a sequential scan of the whole table. On a 47M row table that was **90–300 seconds per single row update** and is what stalled the hourly jobs. Repair it once (7 minutes on 47M rows, no write blocking, then a short lock to attach it):

```sql
CREATE UNIQUE INDEX CONCURRENTLY wallet_balances_pkey_tmp ON wallet_balances (id);
ALTER TABLE wallet_balances ADD CONSTRAINT wallet_balances_pkey PRIMARY KEY USING INDEX wallet_balances_pkey_tmp;
```

The checker warns in the log when the primary key is missing, so this cannot regress silently.

### Pending-work indexes

The two "next batch" queries are backed by partial indexes. The checker creates them automatically (`CREATE INDEX CONCURRENTLY IF NOT EXISTS`); they are cheap after the first build and shrink as work is done. You can also build them by hand:

```sql
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_wallet_pending_address ON wallet_balances (id)
  WHERE deleted_at IS NULL AND mnemonic IS NOT NULL AND mnemonic <> ''
  AND (cosmos_address IS NULL OR cosmos_address = '');

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_wallet_pending_balance ON wallet_balances (id)
  WHERE deleted_at IS NULL AND cosmos_address IS NOT NULL AND cosmos_address <> ''
  AND (cosmos_balance IS NULL OR cosmos_balance = '');
```

## Cron Job Setup

To run the checker command automatically on a schedule, you can set up a cron job. The checker supports a `--prod` flag for production mode.

### Production Mode (`--prod`)

When running with the `--prod` flag:
- Console output is suppressed (logs are written to `checker.log` in the checker directory)
- A summary message is sent to Telegram when the command completes, showing how many rows were checked (disable with `SEND_WALLET_CNT=false`; see the daily `stats` command below)
- A lock file (`./checker.lock`) prevents the scheduled jobs from running at the same time

**If the checker gets stuck**: the lock file contains the PID of the running process. A lock whose process is gone is removed automatically, so `rm checker.lock` is only needed if you are sure the process is not running.

**Performance** (47M row table, database on a spinning USB disk):

| Command | Measured | At the cron limit |
|---|---|---|
| `-migrate-addresses` | ~0.8 s/wallet (`gaiad` is the cost) | `-limit=2250`: ~30 min |
| checker, `-concurrency=4` | ~12 wallets/s | `-limit=5000`: ~7 min |

### Recommended crontab

The three scheduled jobs share one lock file, so they must not overlap. Migration takes ~30 min at `-limit=2250`; the other two are short batches. Measured throughput after the database fix is ~0.8 s/wallet for migration and ~12 wallets/s for checks, so this schedule uses ~45 of the 60 minutes. `SEND_WALLET_CNT=false` suppresses the per-run summaries; the separate daily `stats` job sends one cumulative message per day instead (it does not take the checker lock).

Build the binary **once** (do not pass `--prod` to `go build`):

```bash
cd /mnt/usb/projects/lucky-cosmos/checker && go build -o lucky-cosmos-checker .
```

Crontab:

```bash
# Address migration: 05:05 -> ~05:35 (2250 wallets, ~0.8 s each)
5  * * * * cd /mnt/usb/projects/lucky-cosmos/checker && PATH=$PATH:/home/swenro11/go/bin SEND_WALLET_CNT=false ./lucky-cosmos-checker -migrate-addresses --prod --limit=2250 >> migrate-addresses.log 2>&1

# One-off cleanup of the 429 "zero" rows: 05:40 -> ~05:47 (remove when the count reaches 0)
40 * * * * cd /mnt/usb/projects/lucky-cosmos/checker && SEND_WALLET_CNT=false ./lucky-cosmos-checker --prod --recheck-zero-before=2026-11-27 --limit=5000 >> checker.log 2>&1

# Balance checker, new wallets: 05:50 -> ~05:57 (5000 wallets, 4 workers)
# Checks balances and sends Telegram alerts for funded wallets; per-run summary disabled
50 * * * * cd /mnt/usb/projects/lucky-cosmos/checker && SEND_WALLET_CNT=false ./lucky-cosmos-checker --prod --limit=5000 --concurrency=4 >> checker.log 2>&1

# Daily summary (1 Telegram message per day)
0 2 * * * cd /mnt/usb/projects/lucky-cosmos/checker && ./lucky-cosmos-checker stats >> stats.log 2>&1
```

The daily `stats` command (`./lucky-cosmos-checker stats`) sends one cumulative Telegram summary: total wallets, with Cosmos address, checked, and with Cosmos balance > 0. It does not pass `--prod` or take the lock.

If a run overruns into the next slot, the next job exits with `Another instance is already running` and the hour is lost — lower `-limit` before raising `-concurrency`.

To edit your crontab and verify the entries are saved:

```bash
crontab -e
crontab -l | grep lucky-cosmos
```

### Monitoring

- Check the log file: `tail -f checker.log`
- If `Another instance is already running` appears, an earlier run is still busy — that is normal protection, not an error.
- `ERROR: ... status 429` means the public Cosmos API is rate-limiting you. Those wallets are **not** marked as checked and are retried on the next run. Lower `-concurrency` if it keeps happening.
- While the 429 cleanup runs, its progress is the row count in [Re-checking balances](#re-checking-balances-stored-during-api-errors); each run logs `Re-checking N wallets ...`.

### Log rotation

Both cron entries append forever, and the old builds wrote a log line (including full SQL with mnemonics) for every wallet. Rotate them:

```bash
cat > /etc/logrotate.d/lucky-cosmos <<'EOF'
/mnt/usb/projects/lucky-cosmos/checker/*.log {
    weekly
    rotate 2
    compress
    missingok
    notifempty
    copytruncate
}
EOF
```

> **Security note**: logs written by versions before this change contain wallet mnemonics in clear text (GORM's slow-query logger printed the full `UPDATE` statement). Delete or truncate those files, and treat any mnemonic that was in them as exposed.

