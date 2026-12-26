package store

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type RouteAffinity struct {
	Identity         string        `gorm:"primaryKey"`
	SiteModelID      uuid.UUID     `gorm:"type:uuid"`
	SiteCredentialID uuid.NullUUID `gorm:"type:uuid"`
	CachedTokens     int
	ExpiresAt        time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type RouteAffinityRepository struct {
	db *gorm.DB
}

func NewRouteAffinityRepository(db *gorm.DB) RouteAffinityRepository {
	return RouteAffinityRepository{db: db}
}

func (r RouteAffinityRepository) Find(ctx context.Context, identity string, now time.Time) (RouteAffinity, bool, error) {
	var items []RouteAffinity
	err := r.db.WithContext(ctx).
		Where(map[string]any{"identity": identity}).
		Where(clause.Gt{Column: clause.Column{Name: "expires_at"}, Value: now}).
		Limit(1).Find(&items).Error
	if err != nil {
		return RouteAffinity{}, false, fmt.Errorf("get route affinity: %w", err)
	}
	if len(items) == 0 {
		return RouteAffinity{}, false, nil
	}
	return items[0], true, nil
}

func (r RouteAffinityRepository) Upsert(ctx context.Context, item RouteAffinity) error {
	err := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "identity"}},
		DoUpdates: clause.AssignmentColumns([]string{"site_model_id", "site_credential_id", "cached_tokens", "expires_at", "updated_at"}),
	}).Create(&item).Error
	if err != nil {
		return fmt.Errorf("save route affinity: %w", err)
	}
	return nil
}

func (r RouteAffinityRepository) DeleteExpired(ctx context.Context, before time.Time, limit int) (int64, error) {
	if r.db == nil {
		return 0, fmt.Errorf("route affinity store is not initialized")
	}
	if limit <= 0 {
		limit = 5000
	}
	expired := clause.Lte{Column: clause.Column{Name: "expires_at"}, Value: before}
	var items []RouteAffinity
	if err := r.db.WithContext(ctx).
		Where(expired).
		Clauses(clause.OrderBy{Columns: []clause.OrderByColumn{{Column: clause.Column{Name: "expires_at"}}}}).
		Limit(limit).Find(&items).Error; err != nil {
		return 0, fmt.Errorf("list expired route affinities: %w", err)
	}
	if len(items) == 0 {
		return 0, nil
	}
	identities := make([]any, len(items))
	for index, item := range items {
		identities[index] = item.Identity
	}
	result := r.db.WithContext(ctx).
		Where(clause.IN{Column: clause.Column{Name: "identity"}, Values: identities}).
		Where(expired).
		Delete(&RouteAffinity{})
	if result.Error != nil {
		return 0, fmt.Errorf("delete expired route affinities: %w", result.Error)
	}
	return result.RowsAffected, nil
}
