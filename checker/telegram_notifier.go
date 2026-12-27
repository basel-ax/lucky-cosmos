package main

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// sendTelegramNotification sends a message to a specified Telegram chat.
// It notifies the user about a wallet with a positive balance or a custom message.
func sendTelegramNotification(botToken, chatIDStr, messageText string) error {
	// Convert the chat ID string from environment variables to an int64,
	// which is required by the Telegram Bot API library.
	chatID, err := strconv.ParseInt(chatIDStr, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid TELEGRAM_CHAT_ID, must be an integer: %w", err)
	}

	// Get message thread ID for topics/forums (optional)
	messageThreadID := getMessageThreadID()

	// Initialize a new bot instance with the provided token.
	bot, err := tgbotapi.NewBotAPI(botToken)
	if err != nil {
		return fmt.Errorf("failed to create telegram bot: %w", err)
	}

	log.Printf("Authorized on account %s", bot.Self.UserName)

	// Check if the message is a custom summary message (starts with ✅ or 📊)
	if strings.HasPrefix(messageText, "✅") || strings.HasPrefix(messageText, "📊") {
		// Custom summary message - don't add the Atomscan link
		// messageText already contains the full message
	} else {
		// Wallet address message - append Atomscan link
		messageText = fmt.Sprintf(
			"lucky-cosmos: Wallet found!\nAddress: [%s](https://www.atomscan.com/accounts/%s)\nBalance > 0",
			messageText,
			messageText,
		)
	}

	// Create params directly to include message_thread_id
	params := tgbotapi.Params{
		"chat_id": strconv.FormatInt(chatID, 10),
		"text":    messageText,
	}

	if messageThreadID != 0 {
		params["message_thread_id"] = strconv.FormatInt(messageThreadID, 10)
		log.Printf("Sending to topic ID: %d", messageThreadID)
	}

	if _, err := bot.MakeRequest("sendMessage", params); err != nil {
		return fmt.Errorf("failed to send telegram message: %w", err)
	}

	log.Printf("Successfully sent notification: %s", messageText)
	return nil
}

func getMessageThreadID() int64 {
	threadIDStr := os.Getenv("TELEGRAM_TOPIC_ID")
	if threadIDStr == "" {
		return 0
	}

	threadID, err := strconv.ParseInt(threadIDStr, 10, 64)
	if err != nil {
		log.Printf("Warning: Invalid TELEGRAM_TOPIC_ID '%s': %v", threadIDStr, err)
		return 0
	}
	return threadID
}
