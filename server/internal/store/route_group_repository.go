package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RouteGroupStrategyOrdered  = "ordered"
	RouteGroupStrategyWeighted = "weighted"
	RouteGroupStrategyCheapest = "cheapest"
	RouteGroupStrategyFastest  = "fastest"
	RouteGroupStrategySmart    = "smart"

	RouteGroupAccessAll      = "all"
	RouteGroupAccessSelected = "selected"

	RouteGroupAffinityAuto    = "auto"
	RouteGroupAffinitySession = "session"
	RouteGroupAffinityOff     = "off"
)

var ErrRouteGroupNotFound = errors.New("route group not found")

type RouteGroup struct {
	ID                   uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey"`
	Name                 string
	Description          string
	Enabled              bool
	ModelName            string
	Strategy             string
	Access               string
	Affinity             string
	FirstOutputTimeoutMS *int `gorm:"column:first_output_timeout_ms"`
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

func (g RouteGroup) AffinityMode() string {
	if g.Affinity == "" {
		return RouteGroupAffinityAuto
	}
	return g.Affinity
}

type RouteGroupMember struct {
	ID               uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey"`
	GroupID          uuid.UUID
	Position         int
	Tier             int
	Weight           int
	Enabled          bool
	CanonicalModelID uuid.NullUUID `gorm:"type:uuid"`
	SiteModelID      uuid.NullUUID `gorm:"type:uuid"`
	SiteCredentialID uuid.NullUUID `gorm:"type:uuid"`
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type RouteGroupRule struct {
	ID         uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey"`
	GroupID    uuid.UUID
	MemberID   uuid.UUID
	Position   int
	Enabled    bool
	Conditions JSON `gorm:"type:jsonb"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

type APIKeyRouteGroupPermission struct {
	ID           uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey"`
	APIKeyID     uuid.UUID
	RouteGroupID uuid.UUID
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type RouteGroupRepository struct {
	db *gorm.DB
}

func NewRouteGroupRepository(db *gorm.DB) RouteGroupRepository {
	return RouteGroupRepository{db: db}
}

func (r RouteGroupRepository) List(ctx context.Context) ([]RouteGroup, error) {
	var items []RouteGroup
	if err := r.db.WithContext(ctx).Find(&items).Error; err != nil {
		return nil, fmt.Errorf("list route groups: %w", err)
	}
	slices.SortStableFunc(items, func(a, b RouteGroup) int {
		if order := a.CreatedAt.Compare(b.CreatedAt); order != 0 {
			return order
		}
		return slices.Compare(a.ID[:], b.ID[:])
	})
	return items, nil
}

func (r RouteGroupRepository) GetByID(ctx context.Context, id uuid.UUID) (RouteGroup, error) {
	return r.first(ctx, map[string]any{"id": id})
}

func (r RouteGroupRepository) FindByModelName(ctx context.Context, modelName string) (RouteGroup, bool, error) {
	if modelName == "" {
		return RouteGroup{}, false, nil
	}
	item, err := r.first(ctx, map[string]any{"model_name": modelName})
	if errors.Is(err, ErrRouteGroupNotFound) {
		return RouteGroup{}, false, nil
	}
	if err != nil {
		return RouteGroup{}, false, err
	}
	return item, true, nil
}

func (r RouteGroupRepository) first(ctx context.Context, where map[string]any) (RouteGroup, error) {
	var items []RouteGroup
	if err := r.db.WithContext(ctx).Where(where).Limit(1).Find(&items).Error; err != nil {
		return RouteGroup{}, fmt.Errorf("get route group: %w", err)
	}
	if len(items) == 0 || items[0].ID == uuid.Nil {
		return RouteGroup{}, fmt.Errorf("get route group: %w", ErrRouteGroupNotFound)
	}
	return items[0], nil
}

func (r RouteGroupRepository) Create(ctx context.Context, group *RouteGroup) error {
	if err := r.db.WithContext(ctx).Create(group).Error; err != nil {
		return fmt.Errorf("create route group: %w", err)
	}
	return nil
}

func (r RouteGroupRepository) Update(ctx context.Context, group *RouteGroup) error {
	if err := r.db.WithContext(ctx).Save(group).Error; err != nil {
		return fmt.Errorf("update route group: %w", err)
	}
	return nil
}

func (r RouteGroupRepository) Delete(ctx context.Context, id uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where(&RouteGroupRule{GroupID: id}).Delete(&RouteGroupRule{}).Error; err != nil {
			return fmt.Errorf("delete route group rules: %w", err)
		}
		if err := tx.Where(&RouteGroupMember{GroupID: id}).Delete(&RouteGroupMember{}).Error; err != nil {
			return fmt.Errorf("delete route group members: %w", err)
		}
		if err := tx.Where(&APIKeyRouteGroupPermission{RouteGroupID: id}).Delete(&APIKeyRouteGroupPermission{}).Error; err != nil {
			return fmt.Errorf("delete route group permissions: %w", err)
		}
		if err := tx.Where(map[string]any{"id": id}).Delete(&RouteGroup{}).Error; err != nil {
			return fmt.Errorf("delete route group: %w", err)
		}
		return nil
	})
}

func (r RouteGroupRepository) Members(ctx context.Context, groupIDs ...uuid.UUID) ([]RouteGroupMember, error) {
	if len(groupIDs) == 0 {
		return nil, nil
	}
	var items []RouteGroupMember
	if err := r.db.WithContext(ctx).Where(uuidIn("group_id", groupIDs)).Find(&items).Error; err != nil {
		return nil, fmt.Errorf("list route group members: %w", err)
	}
	slices.SortStableFunc(items, func(a, b RouteGroupMember) int {
		if a.Position != b.Position {
			return a.Position - b.Position
		}
		return slices.Compare(a.ID[:], b.ID[:])
	})
	return items, nil
}

func (r RouteGroupRepository) HasMembers(ctx context.Context, groupID uuid.UUID) (bool, error) {
	var items []RouteGroupMember
	if err := r.db.WithContext(ctx).Where(&RouteGroupMember{GroupID: groupID}).Limit(1).Find(&items).Error; err != nil {
		return false, fmt.Errorf("check route group members: %w", err)
	}
	return len(items) > 0, nil
}

func (r RouteGroupRepository) Rules(ctx context.Context, groupIDs ...uuid.UUID) ([]RouteGroupRule, error) {
	if len(groupIDs) == 0 {
		return nil, nil
	}
	var items []RouteGroupRule
	if err := r.db.WithContext(ctx).Where(uuidIn("group_id", groupIDs)).Find(&items).Error; err != nil {
		return nil, fmt.Errorf("list route group rules: %w", err)
	}
	slices.SortStableFunc(items, func(a, b RouteGroupRule) int {
		if a.Position != b.Position {
			return a.Position - b.Position
		}
		return slices.Compare(a.ID[:], b.ID[:])
	})
	return items, nil
}

func (r RouteGroupRepository) SaveRules(ctx context.Context, groupID uuid.UUID, rules []RouteGroupRule) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where(&RouteGroupRule{GroupID: groupID}).Delete(&RouteGroupRule{}).Error; err != nil {
			return fmt.Errorf("clear route group rules: %w", err)
		}
		for position, item := range rules {
			item.GroupID = groupID
			item.Position = position
			if item.ID == uuid.Nil {
				item.ID = uuid.New()
			}
			if err := tx.Create(&item).Error; err != nil {
				return fmt.Errorf("save route group rule: %w", err)
			}
		}
		return nil
	})
}

func (r RouteGroupRepository) SaveMembers(ctx context.Context, groupID uuid.UUID, members []RouteGroupMember) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, 0, len(members))
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ids = ids[:0]
		existing, err := NewRouteGroupRepository(tx).Members(ctx, groupID)
		if err != nil {
			return err
		}
		kept := map[uuid.UUID]RouteGroupMember{}
		for _, item := range members {
			if item.ID != uuid.Nil {
				kept[item.ID] = item
			}
		}
		created := map[uuid.UUID]time.Time{}
		for _, item := range existing {
			if _, ok := kept[item.ID]; ok {
				created[item.ID] = item.CreatedAt
				continue
			}
			if err := tx.Where(&RouteGroupRule{MemberID: item.ID}).Delete(&RouteGroupRule{}).Error; err != nil {
				return fmt.Errorf("delete route group member rules: %w", err)
			}
			if err := tx.Where(map[string]any{"id": item.ID}).Delete(&RouteGroupMember{}).Error; err != nil {
				return fmt.Errorf("delete route group member: %w", err)
			}
		}
		for position, item := range members {
			item.GroupID = groupID
			item.Position = position
			if createdAt, ok := created[item.ID]; ok {
				item.CreatedAt = createdAt
				err = tx.Save(&item).Error
			} else {
				if item.ID == uuid.Nil {
					item.ID = uuid.New()
				}
				err = tx.Create(&item).Error
			}
			if err != nil {
				return fmt.Errorf("save route group member: %w", err)
			}
			ids = append(ids, item.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

func (r RouteGroupRepository) Permissions(ctx context.Context) ([]APIKeyRouteGroupPermission, error) {
	var items []APIKeyRouteGroupPermission
	if err := r.db.WithContext(ctx).Find(&items).Error; err != nil {
		return nil, fmt.Errorf("list route group permissions: %w", err)
	}
	return items, nil
}

func (r RouteGroupRepository) GroupIDsForAPIKey(ctx context.Context, apiKeyID uuid.UUID) ([]uuid.UUID, error) {
	var items []APIKeyRouteGroupPermission
	if err := r.db.WithContext(ctx).Where(&APIKeyRouteGroupPermission{APIKeyID: apiKeyID}).Find(&items).Error; err != nil {
		return nil, fmt.Errorf("list api key route groups: %w", err)
	}
	ids := make([]uuid.UUID, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.RouteGroupID)
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	return ids, nil
}

func (r RouteGroupRepository) Selected(ctx context.Context, apiKeyID uuid.UUID, groupID uuid.UUID) (bool, error) {
	var items []APIKeyRouteGroupPermission
	if err := r.db.WithContext(ctx).Where(&APIKeyRouteGroupPermission{APIKeyID: apiKeyID, RouteGroupID: groupID}).Limit(1).Find(&items).Error; err != nil {
		return false, fmt.Errorf("get api key route group permission: %w", err)
	}
	return len(items) > 0 && items[0].APIKeyID == apiKeyID && items[0].RouteGroupID == groupID, nil
}

func (r RouteGroupRepository) SetAPIKeyGroups(ctx context.Context, apiKeyID uuid.UUID, groupIDs []uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where(&APIKeyRouteGroupPermission{APIKeyID: apiKeyID}).Delete(&APIKeyRouteGroupPermission{}).Error; err != nil {
			return fmt.Errorf("clear api key route groups: %w", err)
		}
		for _, groupID := range uniqueUUIDs(groupIDs) {
			if groupID == uuid.Nil {
				continue
			}
			if err := tx.Create(&APIKeyRouteGroupPermission{APIKeyID: apiKeyID, RouteGroupID: groupID}).Error; err != nil {
				return fmt.Errorf("set api key route group: %w", err)
			}
		}
		return nil
	})
}

func (r RouteGroupRepository) SetGroupAPIKeys(ctx context.Context, groupID uuid.UUID, apiKeyIDs []uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where(&APIKeyRouteGroupPermission{RouteGroupID: groupID}).Delete(&APIKeyRouteGroupPermission{}).Error; err != nil {
			return fmt.Errorf("clear route group api keys: %w", err)
		}
		for _, apiKeyID := range uniqueUUIDs(apiKeyIDs) {
			if apiKeyID == uuid.Nil {
				continue
			}
			if err := tx.Create(&APIKeyRouteGroupPermission{APIKeyID: apiKeyID, RouteGroupID: groupID}).Error; err != nil {
				return fmt.Errorf("set route group api key: %w", err)
			}
		}
		return nil
	})
}

func (r RouteGroupRepository) DeleteMembersBySiteModels(ctx context.Context, siteModelIDs []uuid.UUID) error {
	if len(siteModelIDs) == 0 {
		return nil
	}
	var members []RouteGroupMember
	if err := r.db.WithContext(ctx).Where(uuidIn("site_model_id", siteModelIDs)).Find(&members).Error; err != nil {
		return fmt.Errorf("list route group members: %w", err)
	}
	if len(members) > 0 {
		memberIDs := make([]uuid.UUID, len(members))
		for index, member := range members {
			memberIDs[index] = member.ID
		}
		if err := r.db.WithContext(ctx).Where(uuidIn("member_id", memberIDs)).Delete(&RouteGroupRule{}).Error; err != nil {
			return fmt.Errorf("delete route group member rules: %w", err)
		}
	}
	if err := r.db.WithContext(ctx).Where(uuidIn("site_model_id", siteModelIDs)).Delete(&RouteGroupMember{}).Error; err != nil {
		return fmt.Errorf("delete route group members: %w", err)
	}
	return nil
}

func (r RouteGroupRepository) SuccessfulRequests(ctx context.Context, groupID uuid.UUID, memberID uuid.UUID, since time.Time) (int64, error) {
	where := map[string]any{"route_group_id": groupID, "success": true, "internal": false}
	if memberID != uuid.Nil {
		where["route_group_member_id"] = memberID
	}
	var total int64
	if err := r.db.WithContext(ctx).Model(&RequestLog{}).
		Where(where).
		Where(clause.Gte{Column: clause.Column{Name: "created_at"}, Value: since}).
		Count(&total).Error; err != nil {
		return 0, fmt.Errorf("count route group requests: %w", err)
	}
	return total, nil
}
