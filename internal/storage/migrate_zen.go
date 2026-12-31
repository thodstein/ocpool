package storage

import (
	"context"
	"errors"
	"strings"

	"ocpool/internal/config"
)

// MigrateZenPool — миграция встроенного фри-пула zen.
//
// Прежний Zen-эндпоинт (https://opencode.ai/zen/v1) с API-ключами отвечает
// 429 FreeUsageLimitError, поэтому пул с этим адресом переводится на рабочий
// эндпоинт бесплатных моделей и помечается free_only=true. Пул, у которого
// адрес уже другой (новый или пользовательский), не трогается — выбранный
// пользователем free_only сохраняется. Идемпотентна; возвращает true, если
// пул был изменён.
func (s *Store) MigrateZenPool(ctx context.Context) (bool, error) {
	p, err := s.GetPool(ctx, "zen")
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	legacy := strings.EqualFold(strings.TrimRight(strings.TrimSpace(p.UpstreamBaseURL), "/"), config.LegacyZenBaseURL)
	if !legacy {
		return false, nil
	}
	p.UpstreamBaseURL = config.FreePoolBaseURL
	p.FreeOnly = true
	if err := s.UpdatePool(ctx, p); err != nil {
		return false, err
	}
	return true, nil
}
