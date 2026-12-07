package public

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/provider"
	"github.com/dujiao-next/internal/repository"
	"github.com/dujiao-next/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func setupLabHandlerTest(t *testing.T) (*gin.Engine, *gorm.DB, *service.LabEntitlementService) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dsn := fmt.Sprintf("file:lab_handler_test_%d?mode=memory&cache=shared", time.Now().UnixNano())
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

	labSvc := service.NewLabEntitlementService(service.LabEntitlementServiceOptions{
		LabRepo:         repository.NewLabEntitlementRepository(db),
		OrderRepo:       repository.NewOrderRepository(db),
		FulfillmentRepo: repository.NewFulfillmentRepository(db),
		ProductRepo:     repository.NewProductRepository(db),
		ProductSKURepo:  repository.NewProductSKURepository(db),
		SigningSecret:   "handler-test-secret",
	})
	h := New(&provider.Container{LabEntitlementService: labSvc})
	r := gin.New()
	g := r.Group("/api/v1/public/lab")
	g.GET("/config", h.GetLabConfig)
	g.POST("/entitlement/redeem", h.RedeemLabEntitlement)
	g.GET("/entitlement/status", h.GetLabEntitlementStatus)
	g.PUT("/progress", h.UpdateLabProgress)
	return r, db, labSvc
}

func TestLabEntitlementHTTPFlow(t *testing.T) {
	r, db, labSvc := setupLabHandlerTest(t)

	// 1. GET /config
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/public/lab/config", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on config, got %d: %s", w.Code, w.Body.String())
	}

	// 2. 创建一条已支付小备订单并签发激活码
	now := time.Now().UTC()
	order := &models.Order{
		OrderNo:          "XB-HTTP-001",
		GuestEmail:       "parent@example.com",
		GuestPassword:    "pass1234",
		Status:           constants.OrderStatusPaid,
		Currency:         "CNY",
		TotalAmount:      models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		OnlinePaidAmount: models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := db.Create(order).Error; err != nil {
		t.Fatalf("create order failed: %v", err)
	}
	item := &models.OrderItem{
		OrderID:         order.ID,
		ProductID:       1,
		SKUID:           1,
		TitleJSON:       models.JSON{"zh-CN": "小备冲刺包"},
		SKUSnapshotJSON: models.JSON{"sku_code": service.LabPlanSlugTerm2026F},
		Quantity:        1,
		UnitPrice:       models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		TotalPrice:      models.NewMoneyFromDecimal(decimal.RequireFromString("19.90")),
		FulfillmentType: constants.FulfillmentTypeManual,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := db.Create(item).Error; err != nil {
		t.Fatalf("create item failed: %v", err)
	}
	if ok, err := labSvc.ProvisionForPaidOrder(order); err != nil || !ok {
		t.Fatalf("provision failed: ok=%v err=%v", ok, err)
	}
	ent, _ := repository.NewLabEntitlementRepository(db).GetByOrderID(order.ID)

	// 3. POST /entitlement/redeem
	redeemBody, _ := json.Marshal(map[string]string{
		"code":      ent.Code,
		"device_id": "iphone-browser-001",
	})
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/public/lab/entitlement/redeem", bytes.NewReader(redeemBody))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("redeem expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var redeemResp struct {
		StatusCode int `json:"status_code"`
		Data       struct {
			Active   bool   `json:"active"`
			LabToken string `json:"lab_token"`
			Code     string `json:"code"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &redeemResp); err != nil {
		t.Fatalf("decode redeem resp failed: %v", err)
	}
	if !redeemResp.Data.Active || redeemResp.Data.LabToken == "" {
		t.Fatalf("expected active lab token, got %+v", redeemResp)
	}

	// 4. PUT /progress
	progBody, _ := json.Marshal(map[string]interface{}{
		"progress": map[string]interface{}{"version": 1, "energy": 80},
	})
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/public/lab/progress", bytes.NewReader(progBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Lab-Token", redeemResp.Data.LabToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("put progress expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// 5. GET /entitlement/status
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/public/lab/entitlement/status", nil)
	req.Header.Set("X-Lab-Token", redeemResp.Data.LabToken)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get status expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte(`"active":true`)) || !bytes.Contains(w.Body.Bytes(), []byte(`"energy":80`)) {
		t.Fatalf("unexpected status response: %s", w.Body.String())
	}
}
