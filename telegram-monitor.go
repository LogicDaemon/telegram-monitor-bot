package main

import (
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// telegramURLPattern matches a Telegram Bot API URL. The path contains the
// bot token (https://api.telegram.org/bot<token>/<method>), so only the host
// is kept in reports.
var telegramURLPattern = regexp.MustCompile(`https://api\.telegram\.org/[^\s"]*`)

// redactTelegramSecrets removes the path part of Telegram Bot API URLs from an error,
// keeping the host for diagnostics.
func redactTelegramSecrets(err error) error {
	return errors.New(telegramURLPattern.ReplaceAllString(err.Error(), "https://api.telegram.org"))
}

// func sendToTelegram(botToken string, channelID int64, message string) error {
// 	bot, err := tgbotapi.NewBotAPI(botToken)
// 	if err != nil {
// 		return fmt.Errorf("error initializing bot: %v", err)
// 	}

// 	msg := tgbotapi.NewMessage(channelID, message)

// 	_, err = bot.Send(msg)
// 	if err != nil {
// 		return fmt.Errorf("error sending message: %v", err)
// 	}

// 	return nil
// }

// monitoringStartMessage is the message that opens the monitoring period. The
// per-minute updates that follow carry the current time, so this text is the
// statement that monitoring began at this moment.
func monitoringStartMessage() string {
	return fmt.Sprintf("Наблюдение начато %s", time.Now().Format(time.RFC1123))
}

func monitoringRetryMessage() string {
	return fmt.Sprintf("Был сбой, переподключение %s", time.Now().Format(time.RFC1123))
}

func runTelegramNotifier(settings *Settings, bot *tgbotapi.BotAPI, errorStore *StatusStore) {
	msgText := monitoringStartMessage()
	for {
		msgConf := tgbotapi.NewMessage(settings.TelegramChannelID, msgText)

		msg, err := bot.Send(msgConf)
		if err != nil {
			if strings.Contains(err.Error(), "chat not found") {
				log.Fatalf("Failed to send initial message (chat not found): %v", err)
			}
			log.Printf("Failed to send initial message: %v", err)
			errorStore.RecordError("telegram", redactTelegramSecrets(err))
			time.Sleep(RetryDelay)
			continue
		}

		msgID := msg.MessageID
		initialDay := time.Now().YearDay()
		ticker := time.NewTicker(time.Minute)
		updateFailed := false
		timeStr := ""

		// Loop to update message
		for range ticker.C {
			now := time.Now()
			if now.YearDay() == initialDay {
				timeStr = fmt.Sprintf(" %s", now.Format("15:04 MST"))
			} else {
				timeStr = fmt.Sprintf(" %s", now.Format("02.01.2006 15:04 MST"))
			}

			updateText := fmt.Sprintf("Связь есть %s (сообщение будет обновляться каждую минуту, пока есть связь)", timeStr)
			if report := errorStore.Report(); report != nil {
				updateText += "\n" + report.String()
			}
			editMsg := tgbotapi.NewEditMessageText(settings.TelegramChannelID, msgID, updateText)

			if _, err := bot.Send(editMsg); err == nil {
				continue
			} else {
				log.Printf("Error updating message: %v", err)
				errorStore.RecordError("telegram", redactTelegramSecrets(err))
			}

			updateFailed = true
			ticker.Stop()
			break
		}

		if updateFailed {
			// The updates stopped, so the next successful send opens a new
			// monitoring period: the start time is taken here, and the outer loop
			// sends it as the new initial message.
			time.Sleep(RetryDelay)
			msgText = monitoringRetryMessage()
		}
	}
}
