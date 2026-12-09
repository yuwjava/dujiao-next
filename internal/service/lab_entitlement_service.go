package service

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/mail"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dujiao-next/internal/config"
	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/logger"
	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/queue"
	"github.com/dujiao-next/internal/repository"

	"gorm.io/gorm"
)

const (
	LabSKUCodePrefix        = "xiaobei_"
	LabPlanSlugTerm2026F    = "xiaobei_term_2026f"
	LabPlanSlugYearAll      = "xiaobei_year_all"
	LabDefaultMaxDevices    = 3
	LabProgressMaxBytes     = 16 * 1024
	LabPlayBaseURL          = "https://beikevip.site/play/"
	LabGuestSyntheticDomain = "@guest.beikevip.site"
	SettingKeyLabPlanRules  = "lab_plan_rules"

	LabValidityModePermanent    = "permanent"
	LabValidityModeFixedDate    = "fixed_date"
	LabValidityModeDurationDays = "duration_days"

	labCodeAlphabet          = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	labWechatProofTTLSeconds = 1800 // 30 分钟内有效，足以覆盖支付完成回跳与绑定
)

var (
	ErrLabEntitlementInvalid  = errors.New("lab entitlement invalid")
	ErrLabEntitlementNotFound = errors.New("lab entitlement not found")
	ErrLabEntitlementExpired  = errors.New("lab entitlement expired")
	ErrLabEntitlementRevoked  = errors.New("lab entitlement revoked")
	ErrLabOrderNotPaid        = errors.New("lab order not paid")
	ErrLabTokenInvalid        = errors.New("lab token invalid")
	ErrLabWechatProofInvalid  = errors.New("lab wechat proof invalid")
	ErrLabEmailNotConfigured  = errors.New("lab email service not configured")
	ErrLabProgressTooLarge    = errors.New("lab progress payload too large")
	ErrLabProgressInvalid     = errors.New("lab progress payload invalid")
)

// LabPlanRule 可配置的实验室 SKU 套餐规则（支持永久 / 固定截止日 / 购买后 N 天与精细化内容范围）
type LabPlanRule struct {
	SKUCode        string      `json:"sku_code"`
	Title          string      `json:"title"`
	Subtitle       string      `json:"subtitle"`
	Badge          string      `json:"badge"`
	OriginalPrice  string      `json:"original_price"`
	ValidityMode   string      `json:"validity_mode"` // permanent | fixed_date | duration_days
	FixedExpiresAt string      `json:"fixed_expires_at,omitempty"`
	DurationDays   int         `json:"duration_days,omitempty"`
	MaxDevices     int         `json:"max_devices"`
	Scope          models.JSON `json:"scope"`
	Highlights     []string    `json:"highlights,omitempty"`
	Enabled        bool        `json:"enabled"`
	SortOrder      int         `json:"sort_order"`
}

func defaultLabPlanRules() []LabPlanRule {
	return []LabPlanRule{
		{
			SKUCode:        LabPlanSlugTerm2026F,
			Title:          "本学期上册必考实验冲刺包",
			Subtitle:       "覆盖期末压轴对比实验 · 家庭 3 台设备共享",
			Badge:          "期末主力推荐",
			OriginalPrice:  "39.90",
			ValidityMode:   LabValidityModeFixedDate,
			FixedExpiresAt: "2027-02-28",
			MaxDevices:     3,
			Scope: models.JSON{
				"all_lessons": true,
				"grade_terms": []string{},
				"lesson_ids":  []string{},
				"features":    []string{"preview", "review", "quiz", "mock_exam", "pdf_pack"},
				"pdf_pack":    true,
			},
			Highlights: []string{
				"解锁上册全部必考实验课与 24 道高频变形真题",
				"逐题错因避坑解析 + 考前 3 句话速记口诀",
				"小备全套装扮勋章 + 换手机云端同步与微信找回",
			},
			Enabled:   true,
			SortOrder: 10,
		},
		{
			SKUCode:       LabPlanSlugYearAll,
			Title:         "全年上下册 + 跨年级家庭畅学卡",
			Subtitle:      "365 天畅学 3~6 年级上下册新课 · 5 台设备",
			Badge:         "寒假预习 / 二宝超值",
			OriginalPrice: "128.00",
			ValidityMode:  LabValidityModeDurationDays,
			DurationDays:  365,
			MaxDevices:    5,
			Scope: models.JSON{
				"all_lessons": true,
				"grade_terms": []string{},
				"lesson_ids":  []string{},
				"features":    []string{"preview", "review", "quiz", "mock_exam", "pdf_pack"},
				"pdf_pack":    true,
			},
			Highlights: []string{
				"全年畅学 3~6 年级上下册全部同步实验（含寒假下册新课）",
				"同步预习 / 期末仿真模拟考 / 错题本与可打印通关手卡",
				"最多 5 台家庭设备共享，大宝二宝一起用更划算",
			},
			Enabled:   true,
			SortOrder: 20,
		},
	}
}

func normalizeLabPlanRule(raw LabPlanRule) LabPlanRule {
	rule := raw
	rule.SKUCode = strings.ToLower(strings.TrimSpace(rule.SKUCode))
	rule.Title = strings.TrimSpace(rule.Title)
	if rule.Title == "" {
		rule.Title = "小备科学实验室会员"
	}
	rule.Subtitle = strings.TrimSpace(rule.Subtitle)
	rule.Badge = strings.TrimSpace(rule.Badge)
	rule.OriginalPrice = strings.TrimSpace(rule.OriginalPrice)
	if rule.MaxDevices <= 0 {
		rule.MaxDevices = LabDefaultMaxDevices
	}
	if rule.MaxDevices > 20 {
		rule.MaxDevices = 20
	}
	mode := strings.ToLower(strings.TrimSpace(rule.ValidityMode))
	switch mode {
	case LabValidityModePermanent:
		rule.ValidityMode = LabValidityModePermanent
		rule.FixedExpiresAt = ""
		rule.DurationDays = 0
	case LabValidityModeFixedDate:
		rule.ValidityMode = LabValidityModeFixedDate
		rule.FixedExpiresAt = strings.TrimSpace(rule.FixedExpiresAt)
		if rule.FixedExpiresAt == "" {
			rule.FixedExpiresAt = "2027-02-28"
		}
		rule.DurationDays = 0
	default:
		rule.ValidityMode = LabValidityModeDurationDays
		rule.FixedExpiresAt = ""
		if rule.DurationDays <= 0 {
			rule.DurationDays = 365
		}
	}
	if len(rule.Scope) == 0 {
		rule.Scope = models.JSON{
			"all_lessons": true,
			"grade_terms": []string{},
			"lesson_ids":  []string{},
			"features":    []string{"preview", "review", "quiz", "mock_exam", "pdf_pack"},
			"pdf_pack":    true,
		}
	} else {
		rule.Scope = cloneJSON(rule.Scope)
	}
	return rule
}

func (r LabPlanRule) expiresLabel() string {
	switch r.ValidityMode {
	case LabValidityModePermanent:
		return "永久有效（不限期限）"
	case LabValidityModeFixedDate:
		if r.FixedExpiresAt != "" {
			return "有效期至 " + r.FixedExpiresAt
		}
		return "本学期有效"
	default:
		days := r.DurationDays
		if days <= 0 {
			days = 365
		}
		return fmt.Sprintf("购买起 %d 天有效", days)
	}
}

func (r LabPlanRule) resolveExpiresAt(now time.Time) *time.Time {
	cst := time.FixedZone("CST", 8*3600)
	switch r.ValidityMode {
	case LabValidityModePermanent:
		return nil
	case LabValidityModeFixedDate:
		parsed, err := parseLabDateEndOfDayCST(r.FixedExpiresAt, cst)
		if err != nil {
			fallback := time.Date(2027, 2, 28, 23, 59, 59, 0, cst).UTC()
			return &fallback
		}
		return &parsed
	default:
		days := r.DurationDays
		if days <= 0 {
			days = 365
		}
		t := now.UTC().AddDate(0, 0, days)
		return &t
	}
}

func parseLabDateEndOfDayCST(raw string, cst *time.Location) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, errors.New("empty date")
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t.UTC(), nil
	}
	if d, err := time.ParseInLocation("2006-01-02", trimmed, cst); err == nil {
		return time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 59, 0, cst).UTC(), nil
	}
	if d, err := time.ParseInLocation("2006-01-02 15:04:05", trimmed, cst); err == nil {
		return d.UTC(), nil
	}
	return time.Time{}, errors.New("invalid date format")
}

// LabBoundDevice 已绑定家庭设备记录
type LabBoundDevice struct {
	DeviceID   string `json:"device_id"`
	BoundAt    string `json:"bound_at"`
	LastSeenAt string `json:"last_seen_at"`
}

// LabTokenClaims 紧凑签名 Token 载荷
type LabTokenClaims struct {
	EntitlementID uint   `json:"eid"`
	Code          string `json:"code"`
	DeviceID      string `json:"dev"`
	PlanSlug      string `json:"plan"`
	Exp           int64  `json:"exp"` // 0 表示永久有效
}

// LabPublicPlanDTO 公开套餐配置返回
type LabPublicPlanDTO struct {
	PlanSlug      string      `json:"plan_slug"`
	Title         string      `json:"title"`
	Subtitle      string      `json:"subtitle,omitempty"`
	Badge         string      `json:"badge,omitempty"`
	ExpiresLabel  string      `json:"expires_label"`
	ValidityMode  string      `json:"validity_mode"`
	Available     bool        `json:"available"`
	ProductID     uint        `json:"product_id,omitempty"`
	SKUID         uint        `json:"sku_id,omitempty"`
	Price         string      `json:"price"`
	OriginalPrice string      `json:"original_price,omitempty"`
	Currency      string      `json:"currency"`
	MaxDevices    int         `json:"max_devices"`
	Highlights    []string    `json:"highlights,omitempty"`
	Scope         models.JSON `json:"scope,omitempty"`
}

// LabPublicConfigDTO 公开配置返回（单/多档套餐 + 游客支付渠道 + 验证码开关 + 功能灰度总控）
type LabPublicConfigDTO struct {
	Plan            LabPublicPlanDTO         `json:"plan"`
	Plans           []LabPublicPlanDTO       `json:"plans"`
	PaymentChannels []map[string]interface{} `json:"payment_channels"`
	Captcha         interface{}              `json:"captcha,omitempty"`
	FeatureFlags    LabFeatureFlags          `json:"feature_flags"`
}

// LabRedeemInput 激活或找回权益输入
type LabRedeemInput struct {
	Code          string
	OrderNo       string
	GuestEmail    string
	OrderPassword string
	DeviceID      string
	WxOpenID      string
	WxTS          string
	WxSig         string
}

// LabEntitlementResp 权益激活与状态返回
type LabEntitlementResp struct {
	Active      bool        `json:"active"`
	LabToken    string      `json:"lab_token,omitempty"`
	Code        string      `json:"code,omitempty"`
	PlanSlug    string      `json:"plan_slug,omitempty"`
	LicenseType string      `json:"license_type,omitempty"`
	SchoolName  string      `json:"school_name,omitempty"`
	ExpiresAt   string      `json:"expires_at,omitempty"` // 空串表示永久有效
	Permanent   bool        `json:"permanent,omitempty"`
	Scope       models.JSON `json:"scope,omitempty"`
	PDFURL      string      `json:"pdf_url,omitempty"`
	Progress    models.JSON `json:"progress,omitempty"`
}

// LabEntitlementServiceOptions 构造参数
type LabEntitlementServiceOptions struct {
	LabRepo            repository.LabEntitlementRepository
	OrderRepo          repository.OrderRepository
	FulfillmentRepo    repository.FulfillmentRepository
	ProductRepo        repository.ProductRepository
	ProductSKURepo     repository.ProductSKURepository
	PaymentService     *PaymentService
	CaptchaService     *CaptchaService
	SettingService     *SettingService
	EmailService       *EmailService
	QueueClient        *queue.Client
	DefaultEmailConfig config.EmailConfig
	SigningSecret      string
	PDFURL             string
}

// LabEntitlementService 小备科学实验室会员权益服务
type LabEntitlementService struct {
	labRepo            repository.LabEntitlementRepository
	orderRepo          repository.OrderRepository
	fulfillmentRepo    repository.FulfillmentRepository
	productRepo        repository.ProductRepository
	productSKURepo     repository.ProductSKURepository
	paymentService     *PaymentService
	captchaService     *CaptchaService
	settingService     *SettingService
	emailService       *EmailService
	queueClient        *queue.Client
	defaultEmailConfig config.EmailConfig
	signingSecret      string
	pdfURL             string
}

// NewLabEntitlementService 创建权益服务
func NewLabEntitlementService(opts LabEntitlementServiceOptions) *LabEntitlementService {
	return &LabEntitlementService{
		labRepo:            opts.LabRepo,
		orderRepo:          opts.OrderRepo,
		fulfillmentRepo:    opts.FulfillmentRepo,
		productRepo:        opts.ProductRepo,
		productSKURepo:     opts.ProductSKURepo,
		paymentService:     opts.PaymentService,
		captchaService:     opts.CaptchaService,
		settingService:     opts.SettingService,
		emailService:       opts.EmailService,
		queueClient:        opts.QueueClient,
		defaultEmailConfig: opts.DefaultEmailConfig,
		signingSecret:      strings.TrimSpace(opts.SigningSecret),
		pdfURL:             strings.TrimSpace(opts.PDFURL),
	}
}

func (s *LabEntitlementService) loadPlanRules() []LabPlanRule {
	defaults := defaultLabPlanRules()
	if s == nil || s.settingService == nil {
		return defaults
	}
	raw, err := s.settingService.GetByKey(SettingKeyLabPlanRules)
	if err != nil || len(raw) == 0 {
		return defaults
	}
	listRaw, ok := raw["rules"]
	if !ok || listRaw == nil {
		return defaults
	}
	b, err := json.Marshal(listRaw)
	if err != nil {
		return defaults
	}
	var parsed []LabPlanRule
	if err := json.Unmarshal(b, &parsed); err != nil || len(parsed) == 0 {
		return defaults
	}
	out := make([]LabPlanRule, 0, len(parsed))
	for _, item := range parsed {
		norm := normalizeLabPlanRule(item)
		if norm.SKUCode == "" {
			continue
		}
		out = append(out, norm)
	}
	if len(out) == 0 {
		return defaults
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].SortOrder < out[j].SortOrder
	})
	return out
}

func (s *LabEntitlementService) resolvePlanRule(skuCode string) (LabPlanRule, bool) {
	code := strings.ToLower(strings.TrimSpace(skuCode))
	if !strings.HasPrefix(code, LabSKUCodePrefix) {
		return LabPlanRule{}, false
	}
	for _, rule := range s.loadPlanRules() {
		if rule.SKUCode == code {
			return rule, true
		}
	}
	// 兜底：未来新增任意 xiaobei_* SKU 未配置规则时默认 365 天全站有效，避免漏发权益
	return normalizeLabPlanRule(LabPlanRule{
		SKUCode:      code,
		Title:        "小备科学实验室会员",
		ValidityMode: LabValidityModeDurationDays,
		DurationDays: 365,
		MaxDevices:   LabDefaultMaxDevices,
		Enabled:      true,
	}), true
}

// GetPublicConfig 返回实验室已上架套餐（支持双档/多档锚点）、可用游客支付渠道与验证码配置
func (s *LabEntitlementService) GetPublicConfig() (*LabPublicConfigDTO, error) {
	rules := s.loadPlanRules()
	currency := resolveServiceSiteCurrency(s.settingService)
	if currency == "" {
		currency = constants.SiteCurrencyDefault
	}

	availablePlans := make([]LabPublicPlanDTO, 0, len(rules))
	channels := make([]map[string]interface{}, 0)
	seenChannelID := make(map[uint]struct{})

	for _, rule := range rules {
		if !rule.Enabled || !strings.HasPrefix(rule.SKUCode, LabSKUCodePrefix) {
			continue
		}
		if s.productSKURepo == nil || s.productRepo == nil {
			continue
		}
		sku, err := s.productSKURepo.GetActiveByCode(rule.SKUCode)
		if err != nil {
			return nil, err
		}
		if sku == nil || sku.ProductID == 0 {
			continue
		}
		product, err := s.productRepo.GetByID(strconv.FormatUint(uint64(sku.ProductID), 10))
		if err != nil {
			return nil, err
		}
		if product == nil || !product.IsActive || strings.TrimSpace(product.PurchaseType) == constants.ProductPurchaseMember {
			continue
		}

		dto := LabPublicPlanDTO{
			PlanSlug:      rule.SKUCode,
			Title:         rule.Title,
			Subtitle:      rule.Subtitle,
			Badge:         rule.Badge,
			ExpiresLabel:  rule.expiresLabel(),
			ValidityMode:  rule.ValidityMode,
			Available:     true,
			ProductID:     product.ID,
			SKUID:         sku.ID,
			Price:         sku.PriceAmount.Decimal.StringFixed(2),
			OriginalPrice: rule.OriginalPrice,
			Currency:      currency,
			MaxDevices:    rule.MaxDevices,
			Highlights:    rule.Highlights,
			Scope:         cloneJSON(rule.Scope),
		}
		availablePlans = append(availablePlans, dto)

		if s.paymentService != nil {
			targetAmount := sku.PriceAmount
			rawChannels, err := s.paymentService.GetAvailableChannels(AvailablePaymentChannelFilter{
				TargetAmount: &targetAmount,
				User:         nil, // 游客身份
				PaymentType:  constants.PaymentTypeOrder,
			})
			if err != nil {
				return nil, err
			}
			allowedIDs := s.paymentService.GetAllowedChannelIDsForOrder([]models.OrderItem{{ProductID: product.ID}})
			var allowedSet map[uint]struct{}
			if allowedIDs != nil {
				allowedSet = make(map[uint]struct{}, len(allowedIDs))
				for _, id := range allowedIDs {
					allowedSet[id] = struct{}{}
				}
			}
			for _, ch := range rawChannels {
				id, ok := ch["id"].(uint)
				if !ok {
					continue
				}
				if allowedSet != nil {
					if _, matched := allowedSet[id]; !matched {
						continue
					}
				}
				if _, dup := seenChannelID[id]; !dup {
					seenChannelID[id] = struct{}{}
					channels = append(channels, ch)
				}
			}
		}
	}

	var primaryPlan LabPublicPlanDTO
	if len(availablePlans) > 0 {
		primaryPlan = availablePlans[0]
	} else {
		firstRule := rules[0]
		primaryPlan = LabPublicPlanDTO{
			PlanSlug:      firstRule.SKUCode,
			Title:         firstRule.Title,
			Subtitle:      firstRule.Subtitle,
			Badge:         firstRule.Badge,
			ExpiresLabel:  firstRule.expiresLabel(),
			ValidityMode:  firstRule.ValidityMode,
			Available:     false,
			Price:         "19.90",
			OriginalPrice: firstRule.OriginalPrice,
			Currency:      currency,
			MaxDevices:    firstRule.MaxDevices,
			Highlights:    firstRule.Highlights,
			Scope:         cloneJSON(firstRule.Scope),
		}
	}

	var captchaSetting interface{}
	if s.captchaService != nil {
		if pub, err := s.captchaService.GetPublicSetting(); err == nil {
			captchaSetting = pub
		}
	}

	return &LabPublicConfigDTO{
		Plan:            primaryPlan,
		Plans:           availablePlans,
		PaymentChannels: channels,
		Captcha:         captchaSetting,
		FeatureFlags:    LoadLabFeatureFlagsFromSetting(s.settingService),
	}, nil
}

// SignWechatOpenIDProof 为微信 OAuth2 回调产出的 openid 生成短期 HMAC 防伪签名
func (s *LabEntitlementService) SignWechatOpenIDProof(openID string, now time.Time) (string, string) {
	normalized := strings.TrimSpace(openID)
	if s == nil || normalized == "" || s.signingSecret == "" {
		return "", ""
	}
	ts := strconv.FormatInt(now.UTC().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(s.signingSecret))
	mac.Write([]byte("wx_openid:" + normalized + ":" + ts))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return ts, sig
}

// VerifyWechatOpenIDProof 校验微信 OAuth2 回调 openid 的防伪签名（30 分钟内有效）
func (s *LabEntitlementService) VerifyWechatOpenIDProof(openID, ts, sig string) bool {
	normalized := strings.TrimSpace(openID)
	ts = strings.TrimSpace(ts)
	sig = strings.TrimSpace(sig)
	if s == nil || normalized == "" || ts == "" || sig == "" || s.signingSecret == "" {
		return false
	}
	unixSec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	diff := time.Now().UTC().Unix() - unixSec
	if diff < -120 || diff > labWechatProofTTLSeconds {
		return false
	}
	mac := hmac.New(sha256.New, []byte(s.signingSecret))
	mac.Write([]byte("wx_openid:" + normalized + ":" + ts))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(sig), []byte(expected))
}

// ProvisionForPaidOrder 支付成功后识别 xiaobei_* SKU 并幂等生成激活码与自动履约记录
func (s *LabEntitlementService) ProvisionForPaidOrder(order *models.Order) (bool, error) {
	if s == nil || s.labRepo == nil || s.orderRepo == nil || order == nil || order.ID == 0 {
		return false, nil
	}

	loaded := order
	if len(loaded.Items) == 0 && len(loaded.Children) == 0 {
		fetched, err := s.orderRepo.GetByID(order.ID)
		if err != nil || fetched == nil {
			return false, err
		}
		loaded = fetched
	}

	planRule, matchedOrderIDs := s.extractLabRuleFromOrder(loaded)
	if planRule == nil {
		return false, nil
	}

	now := time.Now().UTC()
	var entitlement *models.LabEntitlement
	var createdNow bool
	guestEmail := strings.ToLower(strings.TrimSpace(loaded.GuestEmail))
	if isSyntheticLabGuestEmail(guestEmail) {
		guestEmail = ""
	}

	err := s.labRepo.Transaction(func(tx *gorm.DB) error {
		labRepoTx := s.labRepo.WithTx(tx)
		orderRepoTx := s.orderRepo.WithTx(tx)

		existing, err := labRepoTx.GetByOrderID(loaded.ID)
		if err != nil {
			return err
		}
		if existing != nil {
			entitlement = existing
			if existing.Email == "" && guestEmail != "" {
				_ = labRepoTx.UpdateFields(existing.ID, map[string]interface{}{
					"email":      guestEmail,
					"updated_at": now,
				})
				existing.Email = guestEmail
			}
		} else {
			code, err := generateUniqueLabCode(labRepoTx)
			if err != nil {
				return err
			}
			orderID := loaded.ID
			entitlement = &models.LabEntitlement{
				Code:             code,
				OrderID:          &orderID,
				OrderNo:          loaded.OrderNo,
				Email:            guestEmail,
				PlanSlug:         planRule.SKUCode,
				ScopeJSON:        cloneJSON(planRule.Scope),
				ExpiresAt:        planRule.resolveExpiresAt(now),
				MaxDevices:       planRule.MaxDevices,
				BoundDevicesJSON: models.JSON{"devices": []interface{}{}},
				ProgressJSON:     models.JSON{},
				Source:           models.LabEntitlementSourceOrder,
				Status:           models.LabEntitlementStatusActive,
				CreatedAt:        now,
				UpdatedAt:        now,
			}
			if err := labRepoTx.Create(entitlement); err != nil {
				return err
			}
			createdNow = true
		}

		payload := s.buildFulfillmentPayload(entitlement, *planRule)
		if s.fulfillmentRepo != nil {
			fulfillmentRepoTx := s.fulfillmentRepo.WithTx(tx)
			for _, targetID := range matchedOrderIDs {
				_, found, err := fulfillmentRepoTx.FindByOrderIDForUpdate(targetID)
				if err != nil {
					return err
				}
				if !found {
					f := &models.Fulfillment{
						OrderID:     targetID,
						Type:        constants.FulfillmentTypeAuto,
						Status:      constants.FulfillmentStatusDelivered,
						Payload:     payload,
						DeliveredAt: &now,
						CreatedAt:   now,
						UpdatedAt:   now,
					}
					if err := fulfillmentRepoTx.Create(f); err != nil {
						return err
					}
				}
				if err := orderRepoTx.UpdateFields(targetID, map[string]interface{}{
					"status":     constants.OrderStatusCompleted,
					"updated_at": now,
				}); err != nil {
					return err
				}
			}
		}

		if len(loaded.Children) > 0 {
			matchedSet := make(map[uint]struct{}, len(matchedOrderIDs))
			for _, id := range matchedOrderIDs {
				matchedSet[id] = struct{}{}
			}
			allCompleted := true
			for i := range loaded.Children {
				if _, ok := matchedSet[loaded.Children[i].ID]; ok {
					loaded.Children[i].Status = constants.OrderStatusCompleted
				}
				if loaded.Children[i].Status != constants.OrderStatusCompleted {
					allCompleted = false
				}
			}
			if allCompleted {
				if err := orderRepoTx.UpdateFields(loaded.ID, map[string]interface{}{
					"status":     constants.OrderStatusCompleted,
					"updated_at": now,
				}); err != nil {
					return err
				}
				loaded.Status = constants.OrderStatusCompleted
			}
		} else {
			loaded.Status = constants.OrderStatusCompleted
		}

		return nil
	})
	if err != nil {
		return false, err
	}

	if order != loaded {
		order.Status = loaded.Status
		for i := range order.Children {
			for j := range loaded.Children {
				if order.Children[i].ID == loaded.Children[j].ID {
					order.Children[i].Status = loaded.Children[j].Status
				}
			}
		}
	}

	if createdNow && s.queueClient != nil && !isSyntheticLabGuestEmail(loaded.GuestEmail) {
		if _, err := enqueueOrderStatusEmailTaskIfEligible(s.orderRepo, s.queueClient, s.settingService, s.defaultEmailConfig, loaded.ID, constants.OrderStatusCompleted); err != nil {
			logger.Warnw("lab_entitlement_enqueue_email_failed",
				"order_id", loaded.ID,
				"order_no", loaded.OrderNo,
				"error", err,
			)
		}
	}

	return true, nil
}

// Redeem 凭激活码或已支付游客订单（邮箱 + 订单号，可选密码）激活/恢复会员，并签发设备绑定的 lab_token；
// 若携带验签通过的微信 openid，自动绑定到 wx_open_id 供后续微信一键找回。
func (s *LabEntitlementService) Redeem(input LabRedeemInput) (*LabEntitlementResp, error) {
	if s == nil || s.labRepo == nil {
		return nil, ErrLabEntitlementInvalid
	}
	deviceID := strings.TrimSpace(input.DeviceID)
	if len(deviceID) < 6 || len(deviceID) > 128 {
		return nil, ErrLabEntitlementInvalid
	}

	code := strings.ToUpper(strings.TrimSpace(input.Code))
	orderNo := strings.TrimSpace(input.OrderNo)

	var ent *models.LabEntitlement
	var err error

	switch {
	case code != "":
		ent, err = s.labRepo.GetByCode(code)
		if err != nil {
			return nil, err
		}
		if ent == nil {
			return nil, ErrLabEntitlementNotFound
		}
	case orderNo != "":
		email := strings.ToLower(strings.TrimSpace(input.GuestEmail))
		password := strings.TrimSpace(input.OrderPassword)
		if email == "" {
			return nil, ErrLabEntitlementInvalid
		}
		var order *models.Order
		if password != "" && s.orderRepo != nil {
			order, err = s.orderRepo.GetByOrderNoAndGuest(orderNo, email, password)
			if err != nil {
				return nil, err
			}
		} else {
			order, err = s.labRepo.FindOrderByOrderNoAndGuestEmail(orderNo, email)
			if err != nil {
				return nil, err
			}
		}
		if order == nil {
			return nil, ErrLabEntitlementNotFound
		}
		if !isOrderEligibleForLabProvision(order.Status) {
			return nil, ErrLabOrderNotPaid
		}
		ent, err = s.labRepo.GetByOrderID(order.ID)
		if err != nil {
			return nil, err
		}
		if ent == nil {
			ok, provErr := s.ProvisionForPaidOrder(order)
			if provErr != nil {
				return nil, provErr
			}
			if !ok {
				return nil, ErrLabEntitlementNotFound
			}
			ent, err = s.labRepo.GetByOrderID(order.ID)
			if err != nil {
				return nil, err
			}
			if ent == nil {
				return nil, ErrLabEntitlementNotFound
			}
		}
	default:
		return nil, ErrLabEntitlementInvalid
	}

	verifiedOpenID := ""
	if openID := strings.TrimSpace(input.WxOpenID); openID != "" {
		if s.VerifyWechatOpenIDProof(openID, input.WxTS, input.WxSig) {
			verifiedOpenID = openID
		}
	}

	return s.activateEntitlementForDevice(ent, deviceID, verifiedOpenID)
}

// RecoverByWechat 凭微信静默授权验签 openid 一键找回该微信号绑定的最新有效会员
func (s *LabEntitlementService) RecoverByWechat(openID, ts, sig, deviceID string) (*LabEntitlementResp, error) {
	if s == nil || s.labRepo == nil {
		return nil, ErrLabEntitlementInvalid
	}
	deviceID = strings.TrimSpace(deviceID)
	if len(deviceID) < 6 || len(deviceID) > 128 {
		return nil, ErrLabEntitlementInvalid
	}
	if !s.VerifyWechatOpenIDProof(openID, ts, sig) {
		return nil, ErrLabWechatProofInvalid
	}
	items, err := s.labRepo.ListActiveByWxOpenID(openID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	for i := range items {
		if !isLabEntitlementExpired(&items[i], now) {
			return s.activateEntitlementForDevice(&items[i], deviceID, "")
		}
	}
	return nil, ErrLabEntitlementNotFound
}

// ResendEmailByAddress 按购买邮箱重发名下有效激活码邮件
func (s *LabEntitlementService) ResendEmailByAddress(email string) (int, error) {
	if s == nil || s.labRepo == nil {
		return 0, ErrLabEntitlementInvalid
	}
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" || isSyntheticLabGuestEmail(normalized) {
		return 0, ErrLabEntitlementInvalid
	}
	if _, err := mail.ParseAddress(normalized); err != nil {
		return 0, ErrLabEntitlementInvalid
	}

	// 兼容补齐：先查历史已付款订单中尚未写入 email 或尚未补发权益的记录
	if orders, err := s.labRepo.ListPaidOrdersByGuestEmail(normalized, 20); err == nil {
		for i := range orders {
			ord := &orders[i]
			_, _ = s.ProvisionForPaidOrder(ord)
		}
	}

	items, err := s.labRepo.ListActiveByEmail(normalized)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	active := make([]models.LabEntitlement, 0, len(items))
	for _, item := range items {
		if !isLabEntitlementExpired(&item, now) {
			active = append(active, item)
		}
	}
	if len(active) == 0 {
		return 0, ErrLabEntitlementNotFound
	}

	if err := s.sendRecoveryEmail(normalized, active); err != nil {
		return 0, err
	}
	return len(active), nil
}

func (s *LabEntitlementService) activateEntitlementForDevice(ent *models.LabEntitlement, deviceID, bindWxOpenID string) (*LabEntitlementResp, error) {
	now := time.Now().UTC()
	if strings.ToLower(strings.TrimSpace(ent.Status)) != models.LabEntitlementStatusActive {
		return nil, ErrLabEntitlementRevoked
	}
	if isLabEntitlementExpired(ent, now) {
		return nil, ErrLabEntitlementExpired
	}
	licenseType := strings.ToLower(strings.TrimSpace(ent.LicenseType))
	if licenseType == "" {
		licenseType = models.LabEntitlementLicenseFamily
	}
	if licenseType == models.LabEntitlementLicenseSchool {
		flags := LoadLabFeatureFlagsFromSetting(s.settingService)
		if !flags.SchoolLicenseEnabled {
			return nil, ErrLabFeatureDisabled
		}
	}

	maxDevices := ent.MaxDevices
	if maxDevices <= 0 {
		maxDevices = LabDefaultMaxDevices
	}
	devices := parseBoundDevices(ent.BoundDevicesJSON)
	devices = upsertBoundDevice(devices, deviceID, maxDevices, now)

	updates := map[string]interface{}{
		"bound_devices_json": encodeBoundDevices(devices),
		"updated_at":         now,
	}
	if bindWxOpenID != "" && ent.WxOpenID == "" {
		updates["wx_open_id"] = bindWxOpenID
		ent.WxOpenID = bindWxOpenID
	}
	if err := s.labRepo.UpdateFields(ent.ID, updates); err != nil {
		return nil, err
	}

	var expUnix int64
	if ent.ExpiresAt != nil {
		expUnix = ent.ExpiresAt.UTC().Unix()
	}
	token, err := s.signToken(LabTokenClaims{
		EntitlementID: ent.ID,
		Code:          ent.Code,
		DeviceID:      deviceID,
		PlanSlug:      ent.PlanSlug,
		Exp:           expUnix,
	})
	if err != nil {
		return nil, err
	}

	return &LabEntitlementResp{
		Active:      true,
		LabToken:    token,
		Code:        ent.Code,
		PlanSlug:    ent.PlanSlug,
		LicenseType: licenseType,
		SchoolName:  strings.TrimSpace(ent.SchoolName),
		ExpiresAt:   formatLabExpiresAt(ent.ExpiresAt),
		Permanent:   ent.ExpiresAt == nil,
		Scope:       ent.ScopeJSON,
		PDFURL:      s.pdfURL,
		Progress:    ent.ProgressJSON,
	}, nil
}

// GetStatus 校验 X-Lab-Token 并返回实时会员状态与云端进度
func (s *LabEntitlementService) GetStatus(token string) (*LabEntitlementResp, error) {
	ent, _, err := s.authenticateToken(token)
	if err != nil {
		return &LabEntitlementResp{Active: false}, nil
	}
	licenseType := strings.ToLower(strings.TrimSpace(ent.LicenseType))
	if licenseType == "" {
		licenseType = models.LabEntitlementLicenseFamily
	}
	if licenseType == models.LabEntitlementLicenseSchool {
		flags := LoadLabFeatureFlagsFromSetting(s.settingService)
		if !flags.SchoolLicenseEnabled {
			return &LabEntitlementResp{Active: false}, nil
		}
	}
	return &LabEntitlementResp{
		Active:      true,
		Code:        ent.Code,
		PlanSlug:    ent.PlanSlug,
		LicenseType: licenseType,
		SchoolName:  strings.TrimSpace(ent.SchoolName),
		ExpiresAt:   formatLabExpiresAt(ent.ExpiresAt),
		Permanent:   ent.ExpiresAt == nil,
		Scope:       ent.ScopeJSON,
		PDFURL:      s.pdfURL,
		Progress:    ent.ProgressJSON,
	}, nil
}

// UpdateProgress 校验 X-Lab-Token 并将孩子闯关进度写入云端（限 16KB）
func (s *LabEntitlementService) UpdateProgress(token string, progress models.JSON) (string, error) {
	ent, _, err := s.authenticateToken(token)
	if err != nil {
		return "", err
	}
	if len(progress) == 0 {
		return "", ErrLabProgressInvalid
	}
	encoded, err := json.Marshal(progress)
	if err != nil {
		return "", ErrLabProgressInvalid
	}
	if len(encoded) > LabProgressMaxBytes {
		return "", ErrLabProgressTooLarge
	}

	now := time.Now().UTC()
	if err := s.labRepo.UpdateFields(ent.ID, map[string]interface{}{
		"progress_json": progress,
		"updated_at":    now,
	}); err != nil {
		return "", err
	}
	return now.Format(time.RFC3339), nil
}

func (s *LabEntitlementService) authenticateToken(token string) (*models.LabEntitlement, *LabTokenClaims, error) {
	claims, err := s.verifyToken(token)
	if err != nil {
		return nil, nil, err
	}
	if s.labRepo == nil {
		return nil, nil, ErrLabTokenInvalid
	}
	ent, err := s.labRepo.GetByID(claims.EntitlementID)
	if err != nil || ent == nil {
		return nil, nil, ErrLabTokenInvalid
	}
	if ent.Code != claims.Code || strings.ToLower(strings.TrimSpace(ent.Status)) != models.LabEntitlementStatusActive {
		return nil, nil, ErrLabEntitlementRevoked
	}
	if isLabEntitlementExpired(ent, time.Now().UTC()) {
		return nil, nil, ErrLabEntitlementExpired
	}
	if !hasBoundDevice(parseBoundDevices(ent.BoundDevicesJSON), claims.DeviceID) {
		return nil, nil, ErrLabTokenInvalid
	}
	return ent, claims, nil
}

func (s *LabEntitlementService) signToken(claims LabTokenClaims) (string, error) {
	if s.signingSecret == "" {
		return "", errors.New("lab token signing secret is empty")
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, []byte(s.signingSecret))
	mac.Write([]byte(payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payloadB64 + "." + sigB64, nil
}

func (s *LabEntitlementService) verifyToken(token string) (*LabTokenClaims, error) {
	token = strings.TrimSpace(token)
	if token == "" || s.signingSecret == "" {
		return nil, ErrLabTokenInvalid
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, ErrLabTokenInvalid
	}
	mac := hmac.New(sha256.New, []byte(s.signingSecret))
	mac.Write([]byte(parts[0]))
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(expectedSig)) {
		return nil, ErrLabTokenInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrLabTokenInvalid
	}
	var claims LabTokenClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, ErrLabTokenInvalid
	}
	if claims.EntitlementID == 0 || claims.Code == "" || claims.DeviceID == "" {
		return nil, ErrLabTokenInvalid
	}
	if claims.Exp > 0 && claims.Exp <= time.Now().UTC().Unix() {
		return nil, ErrLabEntitlementExpired
	}
	return &claims, nil
}

func (s *LabEntitlementService) sendRecoveryEmail(toEmail string, items []models.LabEntitlement) error {
	if len(items) == 0 {
		return ErrLabEntitlementNotFound
	}
	emailSvc := s.resolveActiveEmailService()
	if emailSvc == nil {
		return ErrLabEmailNotConfigured
	}
	cst := time.FixedZone("CST", 8*3600)
	lines := []string{
		"您好！以下是您在「小备科学实验室（备课箱）」名下当前有效的会员激活码：",
		"",
	}
	for idx, ent := range items {
		rule, ok := s.resolvePlanRule(ent.PlanSlug)
		title := ent.PlanSlug
		if ok && rule.Title != "" {
			title = rule.Title
		}
		expText := "永久有效"
		if ent.ExpiresAt != nil {
			expText = "有效期至 " + ent.ExpiresAt.In(cst).Format("2006-01-02")
		}
		lines = append(lines,
			fmt.Sprintf("%d. 【%s】", idx+1, title),
			fmt.Sprintf("   专属激活码：%s", ent.Code),
			fmt.Sprintf("   有效期：%s（最多支持 %d 台家庭设备）", expText, ent.MaxDevices),
			fmt.Sprintf("   一键激活链接：%s?code=%s", LabPlayBaseURL, ent.Code),
			"",
		)
	}
	lines = append(lines,
		"使用方式：在手机微信或浏览器中直接点击上方「一键激活链接」，或在实验室页面点击「找回已购会员」输入激活码即可恢复全部权益与孩子的小备勋章进度。",
		"如非本人操作，请忽略此邮件。",
	)
	subject := "【小备科学实验室】您的专属会员激活码找回通知"
	return emailSvc.SendCustomEmail(toEmail, subject, strings.Join(lines, "\n"))
}

func (s *LabEntitlementService) resolveActiveEmailService() *EmailService {
	if s == nil {
		return nil
	}
	if s.settingService != nil {
		if smtpSetting, err := s.settingService.GetSMTPSetting(s.defaultEmailConfig); err == nil {
			if !smtpSetting.Enabled {
				return nil
			}
			cfg := SMTPSettingToConfig(smtpSetting)
			return NewEmailService(&cfg)
		}
	}
	if s.emailService != nil {
		return s.emailService
	}
	if s.defaultEmailConfig.Enabled {
		cfg := s.defaultEmailConfig
		return NewEmailService(&cfg)
	}
	return nil
}

func (s *LabEntitlementService) buildFulfillmentPayload(ent *models.LabEntitlement, rule LabPlanRule) string {
	expText := "永久有效"
	if ent.ExpiresAt != nil {
		expText = ent.ExpiresAt.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02")
	}
	lines := []string{
		fmt.Sprintf("【%s】已为您自动开通！", rule.Title),
		fmt.Sprintf("专属激活码：%s", ent.Code),
		fmt.Sprintf("一键解锁链接：%s?code=%s", LabPlayBaseURL, ent.Code),
		fmt.Sprintf("有效期：%s（最多支持 %d 台家庭设备共享）", expText, ent.MaxDevices),
	}
	if s.pdfURL != "" {
		lines = append(lines, fmt.Sprintf("期末实验高频考点 PDF：%s", s.pdfURL))
	}
	return strings.Join(lines, "\n")
}

func (s *LabEntitlementService) extractLabRuleFromOrder(order *models.Order) (*LabPlanRule, []uint) {
	if order == nil {
		return nil, nil
	}
	var matchedRule *LabPlanRule
	var matchedIDs []uint

	checkItems := func(targetOrderID uint, items []models.OrderItem) {
		for _, item := range items {
			code := extractSKUCodeFromItem(item)
			if rule, ok := s.resolvePlanRule(code); ok {
				if matchedRule == nil {
					rCopy := rule
					matchedRule = &rCopy
				}
				matchedIDs = append(matchedIDs, targetOrderID)
				return
			}
		}
	}

	if len(order.Children) > 0 {
		for _, child := range order.Children {
			checkItems(child.ID, child.Items)
		}
	} else {
		checkItems(order.ID, order.Items)
	}
	return matchedRule, matchedIDs
}

func isLabEntitlementExpired(ent *models.LabEntitlement, now time.Time) bool {
	if ent == nil || ent.ExpiresAt == nil {
		return false
	}
	return !ent.ExpiresAt.After(now)
}

func formatLabExpiresAt(exp *time.Time) string {
	if exp == nil {
		return ""
	}
	return exp.UTC().Format(time.RFC3339)
}

func extractSKUCodeFromItem(item models.OrderItem) string {
	if len(item.SKUSnapshotJSON) == 0 {
		return ""
	}
	if v, ok := item.SKUSnapshotJSON["sku_code"]; ok {
		if str, ok := v.(string); ok {
			return strings.TrimSpace(str)
		}
	}
	return ""
}

func isOrderEligibleForLabProvision(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case constants.OrderStatusPaid,
		constants.OrderStatusFulfilling,
		constants.OrderStatusPartiallyDelivered,
		constants.OrderStatusDelivered,
		constants.OrderStatusCompleted:
		return true
	default:
		return false
	}
}

func isSyntheticLabGuestEmail(email string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(email)), LabGuestSyntheticDomain)
}

func generateUniqueLabCode(repo repository.LabEntitlementRepository) (string, error) {
	for attempt := 0; attempt < 8; attempt++ {
		code, err := randomLabCode()
		if err != nil {
			return "", err
		}
		existing, err := repo.GetByCode(code)
		if err != nil {
			return "", err
		}
		if existing == nil {
			return code, nil
		}
	}
	return "", errors.New("failed to generate unique lab activation code")
}

func randomLabCode() (string, error) {
	buf := make([]byte, 8)
	max := big.NewInt(int64(len(labCodeAlphabet)))
	for i := range buf {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		buf[i] = labCodeAlphabet[n.Int64()]
	}
	return fmt.Sprintf("XB-%s-%s", string(buf[:4]), string(buf[4:])), nil
}

func parseBoundDevices(raw models.JSON) []LabBoundDevice {
	if len(raw) == 0 {
		return nil
	}
	listRaw, ok := raw["devices"]
	if !ok || listRaw == nil {
		return nil
	}
	b, err := json.Marshal(listRaw)
	if err != nil {
		return nil
	}
	var out []LabBoundDevice
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	return out
}

func encodeBoundDevices(devices []LabBoundDevice) models.JSON {
	arr := make([]interface{}, 0, len(devices))
	for _, d := range devices {
		arr = append(arr, map[string]interface{}{
			"device_id":    d.DeviceID,
			"bound_at":     d.BoundAt,
			"last_seen_at": d.LastSeenAt,
		})
	}
	return models.JSON{"devices": arr}
}

func upsertBoundDevice(devices []LabBoundDevice, deviceID string, maxDevices int, now time.Time) []LabBoundDevice {
	nowStr := now.UTC().Format(time.RFC3339)
	for i := range devices {
		if devices[i].DeviceID == deviceID {
			devices[i].LastSeenAt = nowStr
			return devices
		}
	}
	devices = append(devices, LabBoundDevice{
		DeviceID:   deviceID,
		BoundAt:    nowStr,
		LastSeenAt: nowStr,
	})
	if len(devices) > maxDevices {
		devices = devices[len(devices)-maxDevices:]
	}
	return devices
}

func hasBoundDevice(devices []LabBoundDevice, deviceID string) bool {
	for _, d := range devices {
		if d.DeviceID == deviceID {
			return true
		}
	}
	return false
}

func cloneJSON(src models.JSON) models.JSON {
	dst := make(models.JSON, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
