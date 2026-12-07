package service

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/repository"

	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func setupLabEntitlementTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:lab_entitlement_test_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	if err := db.AutoMigrate(
		&models.Order{},
		&models.OrderItem{},
		&models.Fulfillment{},
		&models.Product{},
		&models.ProductSKU{},
		&models.LabEntitlement{},
	); err != nil {
		t.Fatalf("auto migrate failed: %v", err)
	}
	models.DB = db
	return db
}

func newTestLabService(db *gorm.DB) *LabEntitlementService {
	return NewLabEntitlementService(LabEntitlementServiceOptions{
		LabRepo:         repository.NewLabEntitlementRepository(db),
		OrderRepo:       repository.NewOrderRepository(db),
		FulfillmentRepo: repository.NewFulfillmentRepository(db),
		ProductRepo:     repository.NewProductRepository(db),
		ProductSKURepo:  repository.NewProductSKURepository(db),
		SigningSecret:   "test-xiaobei-signing-secret-2026",
	})
}

func createLabParentChildOrder(t *testing.T, db *gorm.DB, orderNo, skuCode, status string) *models.Order {
	t.Helper()
	now := time.Now().UTC()
	parent := &models.Order{
		OrderNo:          orderNo,
		GuestEmail:       "13800138000@guest.beikevip.site",
		GuestPassword:    "guest-secret-pass",
		Status:           status,
		Currency:         "CNY",
		OriginalAmount:   models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		TotalAmount:      models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		OnlinePaidAmount: models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := db.Create(parent).Error; err != nil {
		t.Fatalf("create parent order failed: %v", err)
	}
	child := &models.Order{
		OrderNo:          orderNo + "-1",
		ParentID:         &parent.ID,
		GuestEmail:       parent.GuestEmail,
		GuestPassword:    parent.GuestPassword,
		Status:           constants.OrderStatusFulfilling,
		Currency:         "CNY",
		OriginalAmount:   models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		TotalAmount:      models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		OnlinePaidAmount: models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := db.Create(child).Error; err != nil {
		t.Fatalf("create child order failed: %v", err)
	}
	item := &models.OrderItem{
		OrderID:   child.ID,
		ProductID: 101,
		SKUID:     201,
		TitleJSON: models.JSON{"zh-CN": "小备期末实验冲刺包"},
		SKUSnapshotJSON: models.JSON{
			"sku_id":   201,
			"sku_code": skuCode,
		},
		UnitPrice:       models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		Quantity:        1,
		TotalPrice:      models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		FulfillmentType: constants.FulfillmentTypeManual,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := db.Create(item).Error; err != nil {
		t.Fatalf("create order item failed: %v", err)
	}
	loaded, err := repository.NewOrderRepository(db).GetByID(parent.ID)
	if err != nil || loaded == nil {
		t.Fatalf("reload parent order failed: %v", err)
	}
	return loaded
}

func TestLabEntitlementProvisionIdempotentAndCompletesOrder(t *testing.T) {
	db := setupLabEntitlementTestDB(t)
	svc := newTestLabService(db)
	order := createLabParentChildOrder(t, db, "XB-ORD-001", LabPlanSlugTerm2026F, constants.OrderStatusPaid)

	ok, err := svc.ProvisionForPaidOrder(order)
	if err != nil || !ok {
		t.Fatalf("expected provision success, ok=%v err=%v", ok, err)
	}
	if order.Status != constants.OrderStatusCompleted {
		t.Fatalf("expected parent order status completed, got %s", order.Status)
	}
	if len(order.Children) != 1 || order.Children[0].Status != constants.OrderStatusCompleted {
		t.Fatalf("expected child order status completed")
	}

	ent1, err := repository.NewLabEntitlementRepository(db).GetByOrderID(order.ID)
	if err != nil || ent1 == nil {
		t.Fatalf("expected entitlement row created, err=%v", err)
	}
	if !strings.HasPrefix(ent1.Code, "XB-") || len(ent1.Code) != 12 {
		t.Fatalf("unexpected code format: %s", ent1.Code)
	}

	// 二次调用必须幂等，不重复生成新激活码或重复履约
	ok2, err := svc.ProvisionForPaidOrder(order)
	if err != nil || !ok2 {
		t.Fatalf("idempotent second call failed: ok=%v err=%v", ok2, err)
	}
	ent2, _ := repository.NewLabEntitlementRepository(db).GetByOrderID(order.ID)
	if ent2.Code != ent1.Code {
		t.Fatalf("expected idempotent code %s, got %s", ent1.Code, ent2.Code)
	}

	// 验证子单已写入含激活码和直达链接的 Fulfillment
	reloaded, _ := repository.NewOrderRepository(db).GetByID(order.ID)
	if reloaded.Children[0].Fulfillment == nil {
		t.Fatalf("expected fulfillment record on child order")
	}
	if !strings.Contains(reloaded.Children[0].Fulfillment.Payload, ent1.Code) {
		t.Fatalf("fulfillment payload missing activation code: %s", reloaded.Children[0].Fulfillment.Payload)
	}
}

func TestLabEntitlementIgnoresNonLabOrders(t *testing.T) {
	db := setupLabEntitlementTestDB(t)
	svc := newTestLabService(db)
	order := createLabParentChildOrder(t, db, "NORMAL-ORD-001", "courseware_grade5", constants.OrderStatusPaid)

	ok, err := svc.ProvisionForPaidOrder(order)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if ok {
		t.Fatalf("non-xiaobei SKU should not trigger lab provisioning")
	}
	if order.Status != constants.OrderStatusPaid {
		t.Fatalf("non-xiaobei order status should remain paid, got %s", order.Status)
	}
}

func TestLabEntitlementRedeemDeviceLimitAndProgressSync(t *testing.T) {
	db := setupLabEntitlementTestDB(t)
	svc := newTestLabService(db)
	order := createLabParentChildOrder(t, db, "XB-ORD-002", LabPlanSlugTerm2026F, constants.OrderStatusPaid)

	// 首次通过游客订单凭据直接激活（含自动兜底补发）
	resp1, err := svc.Redeem(LabRedeemInput{
		OrderNo:       order.OrderNo,
		GuestEmail:    order.GuestEmail,
		OrderPassword: order.GuestPassword,
		DeviceID:      "dev-device-001",
	})
	if err != nil || !resp1.Active || resp1.LabToken == "" {
		t.Fatalf("redeem by order failed: resp=%+v err=%v", resp1, err)
	}

	// 写入学习进度并验证读取
	updatedAt, err := svc.UpdateProgress(resp1.LabToken, models.JSON{
		"version": 1,
		"energy":  120,
		"lessons": map[string]interface{}{"gravity-car": map[string]interface{}{"bestStars": 3}},
	})
	if err != nil || updatedAt == "" {
		t.Fatalf("update progress failed: err=%v", err)
	}

	// 超大进度 (>16KB) 必须拦截
	huge := strings.Repeat("a", LabProgressMaxBytes+64)
	if _, err := svc.UpdateProgress(resp1.LabToken, models.JSON{"blob": huge}); !errors.Is(err, ErrLabProgressTooLarge) {
		t.Fatalf("expected ErrLabProgressTooLarge, got %v", err)
	}

	// 连续绑定第 2、3、4 台设备：第 4 台加入后，最早的 dev-device-001 应被 FIFO 淘汰
	for _, dev := range []string{"dev-device-002", "dev-device-003", "dev-device-004"} {
		resp, err := svc.Redeem(LabRedeemInput{
			Code:     resp1.Code,
			DeviceID: dev,
		})
		if err != nil || !resp.Active {
			t.Fatalf("redeem %s failed: err=%v", dev, err)
		}
		if dev == "dev-device-004" {
			if energy, _ := resp.Progress["energy"].(float64); energy != 120 {
				t.Fatalf("expected synced progress energy=120 on new device, got %#v", resp.Progress)
			}
		}
	}

	// 第 1 台设备已被淘汰，状态接口应返回 active=false
	st1, err := svc.GetStatus(resp1.LabToken)
	if err != nil {
		t.Fatalf("get status error: %v", err)
	}
	if st1.Active {
		t.Fatalf("expected evicted device-001 token to become inactive")
	}
}

func TestLabEntitlementPublicConfigResolvesActiveSKU(t *testing.T) {
	db := setupLabEntitlementTestDB(t)
	svc := newTestLabService(db)

	// 未上架商品时应优雅返回 available=false
	cfgEmpty, err := svc.GetPublicConfig()
	if err != nil {
		t.Fatalf("get public config failed: %v", err)
	}
	if cfgEmpty.Plan.Available {
		t.Fatalf("expected available=false before product exists")
	}

	// 上架 xiaobei_term_2026f 商品后自动识别
	now := time.Now().UTC()
	prod := &models.Product{
		CategoryID:      1,
		Slug:            "xiaobei-term-2026f",
		TitleJSON:       models.JSON{"zh-CN": "小备期末实验冲刺包"},
		PriceAmount:     models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		PurchaseType:    constants.ProductPurchaseGuest,
		FulfillmentType: constants.FulfillmentTypeManual,
		ManualStockTotal: -1,
		IsActive:        true,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := db.Create(prod).Error; err != nil {
		t.Fatalf("create product failed: %v", err)
	}
	sku := &models.ProductSKU{
		ProductID:        prod.ID,
		SKUCode:          LabPlanSlugTerm2026F,
		PriceAmount:      models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		ManualStockTotal: -1,
		IsActive:         true,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := db.Create(sku).Error; err != nil {
		t.Fatalf("create sku failed: %v", err)
	}

	cfgReady, err := svc.GetPublicConfig()
	if err != nil {
		t.Fatalf("get public config ready failed: %v", err)
	}
	if !cfgReady.Plan.Available || cfgReady.Plan.ProductID != prod.ID || cfgReady.Plan.SKUID != sku.ID || cfgReady.Plan.Price != "19.90" {
		t.Fatalf("unexpected resolved plan: %+v", cfgReady.Plan)
	}
}
