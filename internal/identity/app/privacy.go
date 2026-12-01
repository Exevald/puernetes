package app

import (
	"context"
	"fmt"
)

func (s *Service) exportData(ctx context.Context, tx Tx, updateID int64, userID string, chatID int64) error {
	data, err := tx.ExportPersonalData(ctx, userID)
	if err != nil {
		return err
	}
	chunks := splitExport(data, 3000)
	for i, chunk := range chunks {
		message := fmt.Sprintf("Экспорт данных (%d/%d). Для сборки удалите заголовки частей и соедините текст.\n%s", i+1, len(chunks), chunk)
		if err := s.enqueue(ctx, tx, updateID, fmt.Sprintf("export_%04d", i), SendMessageRequest{ChatID: chatID, Text: message}); err != nil {
			return err
		}
	}
	return nil
}

func splitExport(data string, maxBytes int) []string {
	var result []string
	start, size := 0, 0
	for index, char := range data {
		width := len(string(char))
		if size+width > maxBytes {
			result = append(result, data[start:index])
			start, size = index, 0
		}
		size += width
	}
	return append(result, data[start:])
}
