package service

import (
	"fmt"
	"net/mail"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/repository"
)

// AdminLabEntitlementItem 管理端展示的权益单条记录
type AdminLabEntitlementItem struct {
	ID               uint             `json:"id"`
	Code             string           `json:"code"`
	OrderID          *uint            `json:"order_id,omitempty"`
	OrderNo          string           `json:"order_no"`
	Email            string           `json:"email"`
	PlanSlug         string           `json:"plan_slug"`
	PlanTitle        string           `json:"plan_title"`
	LicenseType      string           `json:"license_type"`
	SchoolName       string           `json:"school_name"`
	Scope            models.JSON      `json:"scope"`
	ExpiresAt        string           `json:"expires_at,omitempty"`
	IsPermanent      bool             `json:"is_permanent"`
	IsExpired        bool             `json:"is_expired"`
	MaxDevices       int              `json:"max_devices"`
	BoundDeviceCount int              `json:"bound_device_count"`
	BoundDevices     []LabBoundDevice `json:"bound_devices"`
	HasWechatBound   bool             `json:"has_wechat_bound"`
	Source           string           `json:"source"`
	Note             string           `json:"note"`
	Status           string           `json:"status"`
	CreatedAt        string           `json:"created_at"`
	UpdatedAt        string           `json:"updated_at"`
}

// AdminLabPlanRuleStatus 管理端套餐规则 + 商城对应 SKU 上架状态
type AdminLabPlanRuleStatus struct {
	LabPlanRule
	ExpiresLabel  string `json:"expires_label"`
	SKUExists     bool   `json:"sku_exists"`
	ProductID     uint   `json:"product_id,omitempty"`
	SKUID         uint   `json:"sku_id,omitempty"`
	LivePrice     string `json:"live_price,omitempty"`
	ProductActive bool   `json:"product_active"`
}

// AdminManualGrantLabInput 后台手动发码输入
type AdminManualGrantLabInput struct {
	PlanSlug       string      `json:"plan_slug"`
	LicenseType    string      `json:"license_type"` // family | school
	SchoolName     string      `json:"school_name"`
	Email          string      `json:"email"`
	ValidityMode   string      `json:"validity_mode"` // ""(沿用套餐) | permanent | fixed_date | duration_days
	FixedExpiresAt string      `json:"fixed_expires_at"`
	DurationDays   int         `json:"duration_days"`
	MaxDevices     int         `json:"max_devices"`
	Scope          models.JSON `json:"scope"`
	Note           string      `json:"note"`
	SendEmail      bool        `json:"send_email"`
}

// AdminUpdateLabEntitlementInput 后台修改单条激活码输入
type AdminUpdateLabEntitlementInput struct {
	Status         *string     `json:"status"`
	LicenseType    *string     `json:"license_type"`
	SchoolName     *string     `json:"school_name"`
	SetPermanent   *bool       `json:"set_permanent"`
	ExpiresAt      *string     `json:"expires_at"`  // YYYY-MM-DD 或 RFC3339
	ExtendDays     *int        `json:"extend_days"` // 在当前有效期（已过期则从现在起）上顺延 N 天
	MaxDevices     *int        `json:"max_devices"`
	Email          *string     `json:"email"`
	Note           *string     `json:"note"`
	Scope          models.JSON `json:"scope"`
	ClearWechatBid *bool       `json:"clear_wechat_bind"`
}

// AdminListEntitlements 管理端分页查询实验室激活码列表
func (s *LabEntitlementService) AdminListEntitlements(filter repository.LabEntitlementListFilter) ([]AdminLabEntitlementItem, int64, error) {
	if s == nil || s.labRepo == nil {
		return nil, 0, ErrLabEntitlementInvalid
	}
	rows, total, err := s.labRepo.ListAdmin(filter)
	if err != nil {
		return nil, 0, err
	}
	ruleMap := make(map[string]LabPlanRule)
	for _, r := range s.loadPlanRules() {
		ruleMap[r.SKUCode] = r
	}
	now := time.Now().UTC()
	items := make([]AdminLabEntitlementItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, s.toAdminEntitlementItem(&row, ruleMap, now))
	}
	return items, total, nil
}

// AdminManualGrant 管理端手动签发激活码（不依赖订单，可选立即发邮件）
func (s *LabEntitlementService) AdminManualGrant(input AdminManualGrantLabInput) (*AdminLabEntitlementItem, error) {
	if s == nil || s.labRepo == nil {
		return nil, ErrLabEntitlementInvalid
	}
	planSlug := strings.ToLower(strings.TrimSpace(input.PlanSlug))
	if planSlug == "" {
		planSlug = LabPlanSlugTerm2026F
	}
	if !strings.HasPrefix(planSlug, LabSKUCodePrefix) {
		return nil, ErrLabEntitlementInvalid
	}
	rule, _ := s.resolvePlanRule(planSlug)

	email := strings.ToLower(strings.TrimSpace(input.Email))
	if email != "" {
		if _, err := mail.ParseAddress(email); err != nil {
			return nil, ErrLabEntitlementInvalid
		}
	}

	now := time.Now().UTC()
	var expiresAt *time.Time
	mode := strings.ToLower(strings.TrimSpace(input.ValidityMode))
	if mode == "" {
		expiresAt = rule.resolveExpiresAt(now)
	} else {
		customRule := normalizeLabPlanRule(LabPlanRule{
			SKUCode:        planSlug,
			Title:          rule.Title,
			ValidityMode:   mode,
			FixedExpiresAt: input.FixedExpiresAt,
			DurationDays:   input.DurationDays,
			MaxDevices:     rule.MaxDevices,
		})
		expiresAt = customRule.resolveExpiresAt(now)
	}

	licenseType := strings.ToLower(strings.TrimSpace(input.LicenseType))
	if licenseType != models.LabEntitlementLicenseSchool {
		licenseType = models.LabEntitlementLicenseFamily
	}
	schoolName := strings.TrimSpace(input.SchoolName)
	if len(schoolName) > 120 {
		schoolName = schoolName[:120]
	}

	maxAllowedDevices := 20
	if licenseType == models.LabEntitlementLicenseSchool {
		maxAllowedDevices = 500
	}
	maxDevices := input.MaxDevices
	if maxDevices <= 0 {
		if licenseType == models.LabEntitlementLicenseSchool {
			maxDevices = 100
		} else {
			maxDevices = rule.MaxDevices
		}
	}
	if maxDevices <= 0 {
		maxDevices = LabDefaultMaxDevices
	}
	if maxDevices > maxAllowedDevices {
		maxDevices = maxAllowedDevices
	}

	scope := cloneJSON(rule.Scope)
	if len(input.Scope) > 0 {
		scope = cloneJSON(input.Scope)
	}

	code, err := generateUniqueLabCode(s.labRepo)
	if err != nil {
		return nil, err
	}

	ent := &models.LabEntitlement{
		Code:             code,
		OrderID:          nil,
		OrderNo:          "",
		Email:            email,
		PlanSlug:         planSlug,
		LicenseType:      licenseType,
		SchoolName:       schoolName,
		ScopeJSON:        scope,
		ExpiresAt:        expiresAt,
		MaxDevices:       maxDevices,
		BoundDevicesJSON: models.JSON{"devices": []interface{}{}},
		ProgressJSON:     models.JSON{},
		Source:           models.LabEntitlementSourceManual,
		Note:             strings.TrimSpace(input.Note),
		Status:           models.LabEntitlementStatusActive,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := s.labRepo.Create(ent); err != nil {
		return nil, err
	}

	if input.SendEmail && email != "" {
		_ = s.sendRecoveryEmail(email, []models.LabEntitlement{*ent})
	}

	ruleMap := map[string]LabPlanRule{planSlug: rule}
	item := s.toAdminEntitlementItem(ent, ruleMap, now)
	return &item, nil
}

// AdminUpdateEntitlement 管理端修改单个激活码的状态、有效期、设备上限、邮箱或备注
func (s *LabEntitlementService) AdminUpdateEntitlement(id uint, input AdminUpdateLabEntitlementInput) (*AdminLabEntitlementItem, error) {
	if s == nil || s.labRepo == nil || id == 0 {
		return nil, ErrLabEntitlementInvalid
	}
	ent, err := s.labRepo.GetByID(id)
	if err != nil {
		return nil, err
	}
	if ent == nil {
		return nil, ErrLabEntitlementNotFound
	}

	now := time.Now().UTC()
	cst := time.FixedZone("CST", 8*3600)
	updates := map[string]interface{}{
		"updated_at": now,
	}

	if input.Status != nil {
		st := strings.ToLower(strings.TrimSpace(*input.Status))
		if st != models.LabEntitlementStatusActive && st != models.LabEntitlementStatusRevoked {
			return nil, ErrLabEntitlementInvalid
		}
		updates["status"] = st
		ent.Status = st
	}

	if input.SetPermanent != nil && *input.SetPermanent {
		updates["expires_at"] = nil
		ent.ExpiresAt = nil
	} else if input.ExtendDays != nil && *input.ExtendDays != 0 {
		base := now
		if ent.ExpiresAt != nil && ent.ExpiresAt.After(now) {
			base = *ent.ExpiresAt
		}
		next := base.AddDate(0, 0, *input.ExtendDays)
		updates["expires_at"] = &next
		ent.ExpiresAt = &next
	} else if input.ExpiresAt != nil {
		rawExp := strings.TrimSpace(*input.ExpiresAt)
		if rawExp == "" {
			updates["expires_at"] = nil
			ent.ExpiresAt = nil
		} else {
			parsed, err := parseLabDateEndOfDayCST(rawExp, cst)
			if err != nil {
				return nil, ErrLabEntitlementInvalid
			}
			updates["expires_at"] = &parsed
			ent.ExpiresAt = &parsed
		}
	}

	if input.LicenseType != nil {
		lt := strings.ToLower(strings.TrimSpace(*input.LicenseType))
		if lt != models.LabEntitlementLicenseFamily && lt != models.LabEntitlementLicenseSchool {
			return nil, ErrLabEntitlementInvalid
		}
		updates["license_type"] = lt
		ent.LicenseType = lt
	}
	if input.SchoolName != nil {
		sn := strings.TrimSpace(*input.SchoolName)
		if len(sn) > 120 {
			sn = sn[:120]
		}
		updates["school_name"] = sn
		ent.SchoolName = sn
	}

	if input.MaxDevices != nil {
		maxCap := 20
		if strings.ToLower(strings.TrimSpace(ent.LicenseType)) == models.LabEntitlementLicenseSchool {
			maxCap = 500
		}
		md := *input.MaxDevices
		if md < 1 || md > maxCap {
			return nil, ErrLabEntitlementInvalid
		}
		updates["max_devices"] = md
		ent.MaxDevices = md
	}

	if input.Email != nil {
		em := strings.ToLower(strings.TrimSpace(*input.Email))
		if em != "" {
			if _, err := mail.ParseAddress(em); err != nil {
				return nil, ErrLabEntitlementInvalid
			}
		}
		updates["email"] = em
		ent.Email = em
	}

	if input.Note != nil {
		note := strings.TrimSpace(*input.Note)
		if len(note) > 250 {
			note = note[:250]
		}
		updates["note"] = note
		ent.Note = note
	}

	if len(input.Scope) > 0 {
		cloned := cloneJSON(input.Scope)
		updates["scope_json"] = cloned
		ent.ScopeJSON = cloned
	}

	if input.ClearWechatBid != nil && *input.ClearWechatBid {
		updates["wx_open_id"] = ""
		ent.WxOpenID = ""
	}

	if err := s.labRepo.UpdateFields(ent.ID, updates); err != nil {
		return nil, err
	}

	ruleMap := make(map[string]LabPlanRule)
	for _, r := range s.loadPlanRules() {
		ruleMap[r.SKUCode] = r
	}
	item := s.toAdminEntitlementItem(ent, ruleMap, now)
	return &item, nil
}

// AdminUnbindDevices 管理端一键清空某激活码已绑定的所有设备
func (s *LabEntitlementService) AdminUnbindDevices(id uint) error {
	if s == nil || s.labRepo == nil || id == 0 {
		return ErrLabEntitlementInvalid
	}
	ent, err := s.labRepo.GetByID(id)
	if err != nil {
		return err
	}
	if ent == nil {
		return ErrLabEntitlementNotFound
	}
	return s.labRepo.UpdateFields(ent.ID, map[string]interface{}{
		"bound_devices_json": models.JSON{"devices": []interface{}{}},
		"updated_at":         time.Now().UTC(),
	})
}

// AdminResendEmail 管理端给单个激活码重发通知邮件（可指定临时覆盖邮箱）
func (s *LabEntitlementService) AdminResendEmail(id uint, overrideEmail string) error {
	if s == nil || s.labRepo == nil || id == 0 {
		return ErrLabEntitlementInvalid
	}
	ent, err := s.labRepo.GetByID(id)
	if err != nil {
		return err
	}
	if ent == nil {
		return ErrLabEntitlementNotFound
	}
	target := strings.ToLower(strings.TrimSpace(overrideEmail))
	if target == "" {
		target = strings.ToLower(strings.TrimSpace(ent.Email))
	}
	if target == "" && ent.OrderID != nil && *ent.OrderID > 0 && s.orderRepo != nil {
		if ord, ordErr := s.orderRepo.GetByID(*ent.OrderID); ordErr == nil && ord != nil {
			cand := strings.ToLower(strings.TrimSpace(ord.GuestEmail))
			if cand != "" && !isSyntheticLabGuestEmail(cand) {
				target = cand
			}
		}
	}
	if target == "" {
		return ErrLabEntitlementInvalid
	}
	if _, err := mail.ParseAddress(target); err != nil {
		return ErrLabEntitlementInvalid
	}
	return s.sendRecoveryEmail(target, []models.LabEntitlement{*ent})
}

// AdminListPlanRules 管理端读取所有 SKU 套餐规则并附带商城商品 SKU 绑定状态
func (s *LabEntitlementService) AdminListPlanRules() ([]AdminLabPlanRuleStatus, error) {
	if s == nil {
		return nil, ErrLabEntitlementInvalid
	}
	rules := s.loadPlanRules()
	out := make([]AdminLabPlanRuleStatus, 0, len(rules))
	for _, rule := range rules {
		item := AdminLabPlanRuleStatus{
			LabPlanRule:  rule,
			ExpiresLabel: rule.expiresLabel(),
		}
		if s.productSKURepo != nil && s.productRepo != nil {
			if sku, err := s.productSKURepo.GetActiveByCode(rule.SKUCode); err == nil && sku != nil && sku.ProductID > 0 {
				item.SKUExists = true
				item.ProductID = sku.ProductID
				item.SKUID = sku.ID
				item.LivePrice = sku.PriceAmount.Decimal.StringFixed(2)
				if prod, pErr := s.productRepo.GetByID(strconv.FormatUint(uint64(sku.ProductID), 10)); pErr == nil && prod != nil {
					item.ProductActive = prod.IsActive && strings.TrimSpace(prod.PurchaseType) != constants.ProductPurchaseMember
				}
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// AdminSavePlanRules 管理端保存实验室多 SKU 套餐规则到 settings 表
func (s *LabEntitlementService) AdminSavePlanRules(rules []LabPlanRule) ([]AdminLabPlanRuleStatus, error) {
	if s == nil || s.settingService == nil || len(rules) == 0 {
		return nil, ErrLabEntitlementInvalid
	}
	seen := make(map[string]struct{}, len(rules))
	normalized := make([]LabPlanRule, 0, len(rules))
	for idx, raw := range rules {
		r := normalizeLabPlanRule(raw)
		if !strings.HasPrefix(r.SKUCode, LabSKUCodePrefix) || len(r.SKUCode) <= len(LabSKUCodePrefix) {
			return nil, fmt.Errorf("%w: sku_code must start with %s", ErrLabEntitlementInvalid, LabSKUCodePrefix)
		}
		if _, dup := seen[r.SKUCode]; dup {
			return nil, fmt.Errorf("%w: duplicate sku_code %s", ErrLabEntitlementInvalid, r.SKUCode)
		}
		seen[r.SKUCode] = struct{}{}
		if r.SortOrder == 0 {
			r.SortOrder = (idx + 1) * 10
		}
		if r.ValidityMode == LabValidityModeFixedDate {
			cst := time.FixedZone("CST", 8*3600)
			if _, err := parseLabDateEndOfDayCST(r.FixedExpiresAt, cst); err != nil {
				return nil, fmt.Errorf("%w: invalid fixed_expires_at", ErrLabEntitlementInvalid)
			}
		}
		normalized = append(normalized, r)
	}
	sort.SliceStable(normalized, func(i, j int) bool {
		return normalized[i].SortOrder < normalized[j].SortOrder
	})

	if _, err := s.settingService.Update(SettingKeyLabPlanRules, map[string]interface{}{
		"rules": normalized,
	}); err != nil {
		return nil, err
	}
	return s.AdminListPlanRules()
}

func (s *LabEntitlementService) toAdminEntitlementItem(row *models.LabEntitlement, ruleMap map[string]LabPlanRule, now time.Time) AdminLabEntitlementItem {
	devices := parseBoundDevices(row.BoundDevicesJSON)
	if devices == nil {
		devices = []LabBoundDevice{}
	}
	planTitle := row.PlanSlug
	if rule, ok := ruleMap[row.PlanSlug]; ok && rule.Title != "" {
		planTitle = rule.Title
	}
	source := strings.TrimSpace(row.Source)
	if source == "" {
		if row.OrderID != nil && *row.OrderID > 0 {
			source = models.LabEntitlementSourceOrder
		} else {
			source = models.LabEntitlementSourceManual
		}
	}
	licenseType := strings.ToLower(strings.TrimSpace(row.LicenseType))
	if licenseType == "" {
		licenseType = models.LabEntitlementLicenseFamily
	}
	return AdminLabEntitlementItem{
		ID:               row.ID,
		Code:             row.Code,
		OrderID:          row.OrderID,
		OrderNo:          row.OrderNo,
		Email:            row.Email,
		PlanSlug:         row.PlanSlug,
		PlanTitle:        planTitle,
		LicenseType:      licenseType,
		SchoolName:       strings.TrimSpace(row.SchoolName),
		Scope:            row.ScopeJSON,
		ExpiresAt:        formatLabExpiresAt(row.ExpiresAt),
		IsPermanent:      row.ExpiresAt == nil,
		IsExpired:        isLabEntitlementExpired(row, now),
		MaxDevices:       row.MaxDevices,
		BoundDeviceCount: len(devices),
		BoundDevices:     devices,
		HasWechatBound:   strings.TrimSpace(row.WxOpenID) != "",
		Source:           source,
		Note:             row.Note,
		Status:           row.Status,
		CreatedAt:        row.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:        row.UpdatedAt.UTC().Format(time.RFC3339),
	}
}
