package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const deprecatedAntigravityProvider = "antigravity"

// CleanupDeprecatedOAuthProviders removes legacy records for retired built-in
// OAuth providers (currently Antigravity). Active sites of those types are
// soft-deleted using the standard site deletion contract so historical
// request_logs and usage_records retain their site references, while their
// routing relations, OAuth connections, quota estimate rows, plugin binding
// inputs, and pending OAuth sessions are removed. Safe to call repeatedly.
func CleanupDeprecatedOAuthProviders(ctx context.Context, db *gorm.DB) error {
	if db == nil {
		return nil
	}
	migrator := db.Migrator()
	hasSites := migrator.HasTable(&Site{})
	hasConnections := migrator.HasTable(&OAuthConnection{})
	hasSessions := migrator.HasTable(&OAuthSession{})
	if !hasSites && !hasConnections && !hasSessions {
		return nil
	}

	var activeSiteCount int64
	if hasSites {
		if err := db.WithContext(ctx).
			Model(&Site{}).
			Where("LOWER(TRIM(site_type)) = ? AND status <> ?", deprecatedAntigravityProvider, SiteStatusDeleted).
			Count(&activeSiteCount).Error; err != nil {
			return fmt.Errorf("count deprecated antigravity sites: %w", err)
		}
	}

	var connectionCount int64
	if hasConnections {
		if err := db.WithContext(ctx).
			Model(&OAuthConnection{}).
			Where("LOWER(TRIM(provider)) = ?", deprecatedAntigravityProvider).
			Count(&connectionCount).Error; err != nil {
			return fmt.Errorf("count deprecated antigravity oauth connections: %w", err)
		}
	}

	var sessionCount int64
	if hasSessions {
		if err := db.WithContext(ctx).
			Model(&OAuthSession{}).
			Where("LOWER(TRIM(provider)) = ?", deprecatedAntigravityProvider).
			Count(&sessionCount).Error; err != nil {
			return fmt.Errorf("count deprecated antigravity oauth sessions: %w", err)
		}
	}

	if activeSiteCount == 0 && connectionCount == 0 && sessionCount == 0 {
		return nil
	}

	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return cleanupDeprecatedOAuthProvidersInTx(ctx, tx, hasSites, hasConnections, hasSessions)
	})
}

func cleanupDeprecatedOAuthProvidersInTx(
	ctx context.Context,
	tx *gorm.DB,
	hasSites bool,
	hasConnections bool,
	hasSessions bool,
) error {
	var activeSites []Site
	if hasSites {
		if err := tx.WithContext(ctx).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("LOWER(TRIM(site_type)) = ? AND status <> ?", deprecatedAntigravityProvider, SiteStatusDeleted).
			Find(&activeSites).Error; err != nil {
			return fmt.Errorf("lock deprecated antigravity sites: %w", err)
		}
	}

	var connections []OAuthConnection
	if hasConnections {
		if err := tx.WithContext(ctx).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("LOWER(TRIM(provider)) = ?", deprecatedAntigravityProvider).
			Find(&connections).Error; err != nil {
			return fmt.Errorf("lock deprecated antigravity oauth connections: %w", err)
		}
	}

	var sessionCount int64
	if hasSessions {
		if err := tx.WithContext(ctx).
			Model(&OAuthSession{}).
			Where("LOWER(TRIM(provider)) = ?", deprecatedAntigravityProvider).
			Count(&sessionCount).Error; err != nil {
			return fmt.Errorf("count deprecated antigravity oauth sessions in tx: %w", err)
		}
	}

	if len(activeSites) == 0 && len(connections) == 0 && sessionCount == 0 {
		return nil
	}

	migrator := tx.Migrator()
	hasSiteModels := migrator.HasTable(&SiteModel{})
	hasAPIKeySiteModelPermissions := migrator.HasTable(&APIKeySiteModelPermission{})
	hasRouteCooldowns := migrator.HasTable(&RouteCooldown{})
	hasSiteGroupSites := migrator.HasTable(&SiteGroupSite{})
	hasAPIKeySitePermissions := migrator.HasTable(&APIKeySitePermission{})
	hasSiteAPIKeyModels := migrator.HasTable(&SiteAPIKeyModel{})
	hasSiteAPIKeyStates := migrator.HasTable(&SiteAPIKeyState{})
	hasSiteCredentials := migrator.HasTable(&SiteCredential{})
	hasOAuthConnections := hasConnections
	hasQuotaSnapshots := migrator.HasTable(&OAuthQuotaSnapshot{})
	hasQuotaRounds := migrator.HasTable(&OAuthQuotaWindowRound{})
	hasBindingInputs := migrator.HasTable(&JSPluginBindingInput{})

	connectionIDSet := make(map[uuid.UUID]struct{}, len(connections))
	for _, conn := range connections {
		if conn.ID != uuid.Nil {
			connectionIDSet[conn.ID] = struct{}{}
		}
	}

	siteRepo := NewSiteRepository(tx)
	siteModelRepo := NewSiteModelRepository(tx)
	siteCredRepo := NewSiteCredentialRepository(tx)

	for _, site := range activeSites {
		if !isDeprecatedOAuthProvider(site.SiteType) || SiteDeleted(site) {
			continue
		}
		if hasOAuthConnections {
			var bound []OAuthConnection
			if err := tx.WithContext(ctx).Where(&OAuthConnection{SiteID: &site.ID}).Find(&bound).Error; err != nil {
				return fmt.Errorf("list oauth connections for deprecated site %s: %w", site.ID, err)
			}
			for _, conn := range bound {
				if conn.ID != uuid.Nil {
					connectionIDSet[conn.ID] = struct{}{}
				}
			}
		}
		if hasSiteModels && hasAPIKeySiteModelPermissions {
			models, err := siteModelRepo.ListBySite(ctx, site.ID)
			if err != nil {
				return err
			}
			if len(models) > 0 {
				modelIDs := make([]uuid.UUID, 0, len(models))
				for _, model := range models {
					modelIDs = append(modelIDs, model.ID)
				}
				if err := tx.WithContext(ctx).Where(map[string]any{"site_model_id": modelIDs}).Delete(&APIKeySiteModelPermission{}).Error; err != nil {
					return fmt.Errorf("clear deprecated site model permissions: %w", err)
				}
			}
		}
		if hasRouteCooldowns {
			if err := tx.WithContext(ctx).Where(&RouteCooldown{SiteID: site.ID}).Delete(&RouteCooldown{}).Error; err != nil {
				return fmt.Errorf("clear deprecated site cooldowns: %w", err)
			}
		}
		if hasSiteGroupSites {
			if err := tx.WithContext(ctx).Where(&SiteGroupSite{SiteID: site.ID}).Delete(&SiteGroupSite{}).Error; err != nil {
				return fmt.Errorf("clear deprecated site groups: %w", err)
			}
		}
		if hasAPIKeySitePermissions {
			if err := tx.WithContext(ctx).Where(&APIKeySitePermission{SiteID: site.ID}).Delete(&APIKeySitePermission{}).Error; err != nil {
				return fmt.Errorf("clear deprecated site permissions: %w", err)
			}
		}
		if hasSiteAPIKeyModels {
			if err := tx.WithContext(ctx).Where(&SiteAPIKeyModel{SiteID: site.ID}).Delete(&SiteAPIKeyModel{}).Error; err != nil {
				return fmt.Errorf("clear deprecated site api key models: %w", err)
			}
		}
		if hasSiteAPIKeyStates {
			if err := tx.WithContext(ctx).Where(&SiteAPIKeyState{SiteID: site.ID}).Delete(&SiteAPIKeyState{}).Error; err != nil {
				return fmt.Errorf("clear deprecated site api key states: %w", err)
			}
		}
		if hasSiteCredentials {
			if err := siteCredRepo.DeleteBySite(ctx, site.ID); err != nil {
				return err
			}
		}
		if hasBindingInputs {
			if err := tx.WithContext(ctx).
				Where(map[string]any{"entity_type": "site", "entity_id": site.ID.String()}).
				Delete(&JSPluginBindingInput{}).Error; err != nil {
				return fmt.Errorf("clear deprecated site plugin binding inputs: %w", err)
			}
		}
		if err := siteRepo.Delete(ctx, site.ID); err != nil {
			return err
		}
	}

	if len(connectionIDSet) > 0 {
		connectionIDs := make([]uuid.UUID, 0, len(connectionIDSet))
		connectionIDStrings := make([]string, 0, len(connectionIDSet))
		for id := range connectionIDSet {
			connectionIDs = append(connectionIDs, id)
			connectionIDStrings = append(connectionIDStrings, id.String())
		}
		if hasQuotaSnapshots {
			if err := tx.WithContext(ctx).Where(map[string]any{"oauth_connection_id": connectionIDs}).Delete(&OAuthQuotaSnapshot{}).Error; err != nil {
				return fmt.Errorf("clear deprecated oauth quota snapshots: %w", err)
			}
		}
		if hasQuotaRounds {
			if err := tx.WithContext(ctx).Where(map[string]any{"oauth_connection_id": connectionIDs}).Delete(&OAuthQuotaWindowRound{}).Error; err != nil {
				return fmt.Errorf("clear deprecated oauth quota window rounds: %w", err)
			}
		}
		if hasBindingInputs {
			if err := tx.WithContext(ctx).
				Where(map[string]any{"entity_type": "oauth_connection", "entity_id": connectionIDStrings}).
				Delete(&JSPluginBindingInput{}).Error; err != nil {
				return fmt.Errorf("clear deprecated oauth plugin binding inputs: %w", err)
			}
		}
		if hasOAuthConnections {
			if err := tx.WithContext(ctx).Where(map[string]any{"id": connectionIDs}).Delete(&OAuthConnection{}).Error; err != nil {
				return fmt.Errorf("delete deprecated oauth connections: %w", err)
			}
		}
	}

	if sessionCount > 0 {
		if err := tx.WithContext(ctx).
			Where("LOWER(TRIM(provider)) = ?", deprecatedAntigravityProvider).
			Delete(&OAuthSession{}).Error; err != nil {
			return fmt.Errorf("delete deprecated oauth sessions: %w", err)
		}
	}

	if len(activeSites) > 0 && migrator.HasTable(&CanonicalModel{}) && hasSiteModels {
		if _, err := NewCanonicalModelRepository(tx).ArchiveUnusedAutoCreated(ctx); err != nil {
			return fmt.Errorf("archive unused canonical models after deprecated site cleanup: %w", err)
		}
	}

	return nil
}

func isDeprecatedOAuthProvider(value string) bool {
	return strings.EqualFold(strings.TrimSpace(value), deprecatedAntigravityProvider)
}
