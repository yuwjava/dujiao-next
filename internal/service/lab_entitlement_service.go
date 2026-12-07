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
	LabDefaultMaxDevices    = 3
	LabProgressMaxBytes     = 16 * 1024
	LabPlayBaseURL          = "https://beikevip.site/play/"
	LabGuestSyntheticDomain = "@guest.beikevip.site"
	labCodeAlphabet         = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
)

var (
	ErrLabEntitlementInvalid  = errors.New("lab entitlement invalid")
	ErrLabEntitlementNotFound = errors.New("lab entitlement not found")
	ErrLabEntitlementExpired  = errors.New("lab entitlement expired")
	ErrLabEntitlementRevoked  = errors.New("lab entitlement revoked")
	ErrLabOrderNotPaid        = errors.New("lab order not paid")
	ErrLabTokenInvalid        = errors.New("lab token invalid")
	ErrLabProgressTooLarge    = errors.New("lab progress payload too large")
	ErrLabProgressInvalid     = errors.New("lab progress payload invalid")
)

// LabPlanSpec 实验室会员套餐规格
type LabPlanSpec struct {
	PlanSlug     string
	Title        string
	ExpiresLabel string
	MaxDevices   int
	Scope        models.JSON
	ResolveExp   func(now time.Time) time.Time
}

func resolveLabPlanSpec(skuCode string) (LabPlanSpec, bool) {
	code := strings.ToLower(strings.TrimSpace(skuCode))
	if !strings.HasPrefix(code, LabSKUCodePrefix) {
		return LabPlanSpec{}, false
	}
	cst := time.FixedZone("CST", 8*3600)
	switch code {
	case LabPlanSlugTerm2026F:
		return LabPlanSpec{
			PlanSlug:     LabPlanSlugTerm2026F,
			Title:        "小备期末实验冲刺包",
			ExpiresLabel: "有效期至 2027-02-28",
			MaxDevices:   LabDefaultMaxDevices,
			Scope: models.JSON{
				"all_lessons": true,
				"pdf_pack":    true,
			},
			ResolveExp: func(_ time.Time) time.Time {
				return time.Date(2027, 2, 28, 23, 59, 59, 0, cst).UTC()
			},
		}, true
	default:
		// 未来新增 xiaobei_* 套餐默认按 365 天兜底，不阻断签发
		return LabPlanSpec{
			PlanSlug:     code,
			Title:        "小备科学实验室会员",
			ExpiresLabel: "365 天有效",
			MaxDevices:   LabDefaultMaxDevices,
			Scope: models.JSON{
				"all_lessons": true,
				"pdf_pack":    true,
			},
			ResolveExp: func(now time.Time) time.Time {
				return now.UTC().AddDate(1, 0, 0)
			},
		}, true
	}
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
	Exp           int64  `json:"exp"`
}

// LabPublicPlanDTO 公开套餐配置返回
type LabPublicPlanDTO struct {
	PlanSlug     string `json:"plan_slug"`
	Title        string `json:"title"`
	ExpiresLabel string `json:"expires_label"`
	Available    bool   `json:"available"`
	ProductID    uint   `json:"product_id,omitempty"`
	SKUID        uint   `json:"sku_id,omitempty"`
	Price        string `json:"price"`
	Currency     string `json:"currency"`
	MaxDevices   int    `json:"max_devices"`
}

// LabPublicConfigDTO 公开配置返回（套餐 + 游客支付渠道 + 验证码开关）
type LabPublicConfigDTO struct {
	Plan            LabPublicPlanDTO         `json:"plan"`
	PaymentChannels []map[string]interface{} `json:"payment_channels"`
	Captcha         interface{}              `json:"captcha,omitempty"`
}

// LabRedeemInput 激活或找回权益输入
type LabRedeemInput struct {
	Code          string
	OrderNo       string
	GuestEmail    string
	OrderPassword string
	DeviceID      string
}

// LabEntitlementResp 权益激活与状态返回
type LabEntitlementResp struct {
	Active    bool        `json:"active"`
	LabToken  string      `json:"lab_token,omitempty"`
	Code      string      `json:"code,omitempty"`
	PlanSlug  string      `json:"plan_slug,omitempty"`
	ExpiresAt string      `json:"expires_at,omitempty"`
	Scope     models.JSON `json:"scope,omitempty"`
	PDFURL    string      `json:"pdf_url,omitempty"`
	Progress  models.JSON `json:"progress,omitempty"`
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
		queueClient:        opts.QueueClient,
		defaultEmailConfig: opts.DefaultEmailConfig,
		signingSecret:      strings.TrimSpace(opts.SigningSecret),
		pdfURL:             strings.TrimSpace(opts.PDFURL),
	}
}

// GetPublicConfig 返回首期 ¥19.9 期末冲刺包的动态商品 ID、可用游客支付渠道与验证码配置
func (s *LabEntitlementService) GetPublicConfig() (*LabPublicConfigDTO, error) {
	spec, _ := resolveLabPlanSpec(LabPlanSlugTerm2026F)
	currency := resolveServiceSiteCurrency(s.settingService)
	if currency == "" {
		currency = constants.SiteCurrencyDefault
	}

	plan := LabPublicPlanDTO{
		PlanSlug:     spec.PlanSlug,
		Title:        spec.Title,
		ExpiresLabel: spec.ExpiresLabel,
		Available:    false,
		Price:        "19.90",
		Currency:     currency,
		MaxDevices:   spec.MaxDevices,
	}

	var matchedProduct *models.Product
	var matchedSKU *models.ProductSKU
	if s.productSKURepo != nil && s.productRepo != nil {
		sku, err := s.productSKURepo.GetActiveByCode(LabPlanSlugTerm2026F)
		if err != nil {
			return nil, err
		}
		if sku != nil && sku.ProductID > 0 {
			product, err := s.productRepo.GetByID(strconv.FormatUint(uint64(sku.ProductID), 10))
			if err != nil {
				return nil, err
			}
			if product != nil && product.IsActive && strings.TrimSpace(product.PurchaseType) != constants.ProductPurchaseMember {
				matchedProduct = product
				matchedSKU = sku
				plan.Available = true
				plan.ProductID = product.ID
				plan.SKUID = sku.ID
				plan.Price = sku.PriceAmount.Decimal.StringFixed(2)
			}
		}
	}

	channels := make([]map[string]interface{}, 0)
	if s.paymentService != nil && matchedProduct != nil && matchedSKU != nil {
		targetAmount := matchedSKU.PriceAmount
		rawChannels, err := s.paymentService.GetAvailableChannels(AvailablePaymentChannelFilter{
			TargetAmount: &targetAmount,
			User:         nil, // 游客身份
			PaymentType:  constants.PaymentTypeOrder,
		})
		if err != nil {
			return nil, err
		}
		allowedIDs := s.paymentService.GetAllowedChannelIDsForOrder([]models.OrderItem{{ProductID: matchedProduct.ID}})
		if allowedIDs != nil {
			allowedSet := make(map[uint]struct{}, len(allowedIDs))
			for _, id := range allowedIDs {
				allowedSet[id] = struct{}{}
			}
			for _, ch := range rawChannels {
				if id, ok := ch["id"].(uint); ok {
					if _, matched := allowedSet[id]; matched {
						channels = append(channels, ch)
					}
				}
			}
		} else {
			channels = rawChannels
		}
	}

	var captchaSetting interface{}
	if s.captchaService != nil {
		if pub, err := s.captchaService.GetPublicSetting(); err == nil {
			captchaSetting = pub
		}
	}

	return &LabPublicConfigDTO{
		Plan:            plan,
		PaymentChannels: channels,
		Captcha:         captchaSetting,
	}, nil
}

// ProvisionForPaidOrder 支付成功后识别 xiaobei_* SKU 并幂等生成激活码与自动履约记录
func (s *LabEntitlementService) ProvisionForPaidOrder(order *models.Order) (bool, error) {
	if s == nil || s.labRepo == nil || s.orderRepo == nil || order == nil || order.ID == 0 {
		return false, nil
	}

	// 确保已加载 Items 与 Children
	loaded := order
	if len(loaded.Items) == 0 && len(loaded.Children) == 0 {
		fetched, err := s.orderRepo.GetByID(order.ID)
		if err != nil || fetched == nil {
			return false, err
		}
		loaded = fetched
	}

	planSpec, matchedOrderIDs := extractLabSpecFromOrder(loaded)
	if planSpec == nil {
		return false, nil
	}

	now := time.Now().UTC()
	var entitlement *models.LabEntitlement
	var createdNow bool

	err := s.labRepo.Transaction(func(tx *gorm.DB) error {
		labRepoTx := s.labRepo.WithTx(tx)
		orderRepoTx := s.orderRepo.WithTx(tx)

		existing, err := labRepoTx.GetByOrderID(loaded.ID)
		if err != nil {
			return err
		}
		if existing != nil {
			entitlement = existing
		} else {
			code, err := generateUniqueLabCode(labRepoTx)
			if err != nil {
				return err
			}
			entitlement = &models.LabEntitlement{
				Code:             code,
				OrderID:          loaded.ID,
				OrderNo:          loaded.OrderNo,
				PlanSlug:         planSpec.PlanSlug,
				ScopeJSON:        cloneJSON(planSpec.Scope),
				ExpiresAt:        planSpec.ResolveExp(now),
				MaxDevices:       planSpec.MaxDevices,
				BoundDevicesJSON: models.JSON{"devices": []interface{}{}},
				ProgressJSON:     models.JSON{},
				Status:           models.LabEntitlementStatusActive,
				CreatedAt:        now,
				UpdatedAt:        now,
			}
			if err := labRepoTx.Create(entitlement); err != nil {
				return err
			}
			createdNow = true
		}

		// 写入自动履约内容，确保游客查单页/邮件里可随时找回激活码与一键直达链接
		payload := s.buildFulfillmentPayload(entitlement, *planSpec)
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

		// 若所有子订单均已完成（或为单订单），把父订单同步更新为 completed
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

	// 同步内存状态，避免调用方继续向管理员派发“人工待交付”提醒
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

	// 仅对真实邮箱发完成通知（跳过手机号合成的 @guest.beikevip.site 占位地址）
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

// Redeem 凭激活码或已支付游客订单凭据激活/恢复会员，并签发设备绑定的 lab_token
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
		if email == "" || password == "" || s.orderRepo == nil {
			return nil, ErrLabEntitlementInvalid
		}
		order, err := s.orderRepo.GetByOrderNoAndGuest(orderNo, email, password)
		if err != nil {
			return nil, err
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
			// 兜底补发（兼容后台手工标记已支付等场景）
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

	now := time.Now().UTC()
	if strings.ToLower(strings.TrimSpace(ent.Status)) != models.LabEntitlementStatusActive {
		return nil, ErrLabEntitlementRevoked
	}
	if !ent.ExpiresAt.After(now) {
		return nil, ErrLabEntitlementExpired
	}

	maxDevices := ent.MaxDevices
	if maxDevices <= 0 {
		maxDevices = LabDefaultMaxDevices
	}
	devices := parseBoundDevices(ent.BoundDevicesJSON)
	devices = upsertBoundDevice(devices, deviceID, maxDevices, now)

	if err := s.labRepo.UpdateFields(ent.ID, map[string]interface{}{
		"bound_devices_json": encodeBoundDevices(devices),
		"updated_at":         now,
	}); err != nil {
		return nil, err
	}

	token, err := s.signToken(LabTokenClaims{
		EntitlementID: ent.ID,
		Code:          ent.Code,
		DeviceID:      deviceID,
		PlanSlug:      ent.PlanSlug,
		Exp:           ent.ExpiresAt.UTC().Unix(),
	})
	if err != nil {
		return nil, err
	}

	return &LabEntitlementResp{
		Active:    true,
		LabToken:  token,
		Code:      ent.Code,
		PlanSlug:  ent.PlanSlug,
		ExpiresAt: ent.ExpiresAt.UTC().Format(time.RFC3339),
		Scope:     ent.ScopeJSON,
		PDFURL:    s.pdfURL,
		Progress:  ent.ProgressJSON,
	}, nil
}

// GetStatus 校验 X-Lab-Token 并返回实时会员状态与云端进度
func (s *LabEntitlementService) GetStatus(token string) (*LabEntitlementResp, error) {
	ent, _, err := s.authenticateToken(token)
	if err != nil {
		return &LabEntitlementResp{Active: false}, nil
	}
	return &LabEntitlementResp{
		Active:    true,
		Code:      ent.Code,
		PlanSlug:  ent.PlanSlug,
		ExpiresAt: ent.ExpiresAt.UTC().Format(time.RFC3339),
		Scope:     ent.ScopeJSON,
		PDFURL:    s.pdfURL,
		Progress:  ent.ProgressJSON,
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
	if !ent.ExpiresAt.After(time.Now().UTC()) {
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
	if claims.Exp <= time.Now().UTC().Unix() {
		return nil, ErrLabEntitlementExpired
	}
	return &claims, nil
}

func (s *LabEntitlementService) buildFulfillmentPayload(ent *models.LabEntitlement, spec LabPlanSpec) string {
	lines := []string{
		fmt.Sprintf("【%s】已为您自动开通！", spec.Title),
		fmt.Sprintf("专属激活码：%s", ent.Code),
		fmt.Sprintf("一键解锁链接：%s?code=%s", LabPlayBaseURL, ent.Code),
		fmt.Sprintf("有效期至：%s（最多支持 %d 台家庭设备共享）", ent.ExpiresAt.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02"), ent.MaxDevices),
	}
	if s.pdfURL != "" {
		lines = append(lines, fmt.Sprintf("期末实验高频考点 PDF：%s", s.pdfURL))
	}
	return strings.Join(lines, "\n")
}

func extractLabSpecFromOrder(order *models.Order) (*LabPlanSpec, []uint) {
	if order == nil {
		return nil, nil
	}
	var matchedSpec *LabPlanSpec
	var matchedIDs []uint

	checkItems := func(targetOrderID uint, items []models.OrderItem) {
		for _, item := range items {
			code := extractSKUCodeFromItem(item)
			if spec, ok := resolveLabPlanSpec(code); ok {
				if matchedSpec == nil {
					sCopy := spec
					matchedSpec = &sCopy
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
	return matchedSpec, matchedIDs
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
