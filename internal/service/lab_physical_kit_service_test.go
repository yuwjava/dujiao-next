package service

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/repository"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func setupLabPhase3Test(t *testing.T) (*LabPhysicalKitService, *LabEntitlementService, *SettingService, *gorm.DB) {
	t.Helper()
	dsn := fmt.Sprintf("file:lab_phase3_test_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	sqlDB, err := db.DB()
	if err == nil {
		// SQLite 内存库并发事务串联写锁
		sqlDB.SetMaxOpenConns(1)
	}
	if err := db.AutoMigrate(
		&models.LabEntitlement{},
		&models.LabPhysicalKitBatch{},
		&models.LabPhysicalKitCode{},
		&models.Setting{},
	); err != nil {
		t.Fatalf("auto migrate failed: %v", err)
	}

	labRepo := repository.NewLabEntitlementRepository(db)
	kitRepo := repository.NewLabPhysicalKitRepository(db)
	settingSvc := NewSettingService(repository.NewSettingRepository(db))
	entSvc := NewLabEntitlementService(LabEntitlementServiceOptions{
		LabRepo:        labRepo,
		SettingService: settingSvc,
		SigningSecret:  "test-phase3-secret-key",
	})
	kitSvc := NewLabPhysicalKitService(kitRepo, labRepo, entSvc, settingSvc)
	return kitSvc, entSvc, settingSvc, db
}

func TestLabPhysicalKitBatchConcurrencyAndFeatureFlag(t *testing.T) {
	kitSvc, entSvc, settingSvc, _ := setupLabPhase3Test(t)

	// 1. 后台批量生成 1,000 枚一物一码（验证防重与批量写入）
	batch, err := kitSvc.AdminCreateBatch(AdminCreateKitBatchInput{
		Title:        "四年级上册电学同步实验盒",
		KitSKU:       "KIT-4UP-CIRCUIT",
		GradeTerm:    "四年级上册",
		PlanSlug:     LabPlanSlugYearAll,
		ValidityDays: 365,
		MaxDevices:   3,
		TotalCount:   1000,
		Note:         "首批供应商打样测试",
	})
	if err != nil {
		t.Fatalf("AdminCreateBatch 1000 failed: %v", err)
	}
	if batch.TotalCount != 1000 || batch.RedeemedCount != 0 {
		t.Fatalf("unexpected batch stats: %+v", batch)
	}

	// 2. 导出工厂印刷 CSV（含 UTF-8 BOM 与 ?kit= 扫码链接）
	csvBytes, filename, err := kitSvc.AdminExportBatchCSV(batch.ID)
	if err != nil {
		t.Fatalf("AdminExportBatchCSV failed: %v", err)
	}
	if !strings.HasSuffix(filename, ".csv") || len(csvBytes) < 3 || csvBytes[0] != 0xEF {
		t.Fatalf("unexpected csv export metadata: %s len=%d", filename, len(csvBytes))
	}
	lines := strings.Split(strings.TrimSpace(string(csvBytes[3:])), "\n")
	if len(lines) != 1001 {
		t.Fatalf("expected header + 1000 code rows, got %d lines", len(lines))
	}
	firstRowCols := strings.Split(lines[1], ",")
	sampleCode := firstRowCols[4]
	if !strings.HasPrefix(sampleCode, "BKKIT-") || !strings.Contains(lines[1], "?kit="+sampleCode) {
		t.Fatalf("unexpected first csv row: %s", lines[1])
	}

	// 3. 默认 physical_kit_redeem_enabled=false：前台核销严格返回 ErrLabFeatureDisabled
	if _, err := kitSvc.RedeemKitCode(RedeemLabPhysicalKitInput{
		Code:     sampleCode,
		DeviceID: "device-kit-0001",
	}); !errors.Is(err, ErrLabFeatureDisabled) {
		t.Fatalf("expected ErrLabFeatureDisabled when physical_kit_redeem_enabled=false, got %v", err)
	}

	// 4. 后台开启开关后，24 个协程同时争抢同一枚盒码 -> 仅允许 1 次成功，其余全部返回 ErrLabKitCodeAlreadyUsed
	if _, err := SaveLabFeatureFlagsToSetting(settingSvc, LabFeatureFlags{
		TeacherRewardCouponEnabled: true,
		PhysicalKitRedeemEnabled:   true,
	}); err != nil {
		t.Fatalf("SaveLabFeatureFlagsToSetting failed: %v", err)
	}

	var successCount int32
	var alreadyUsedCount int32
	var wg sync.WaitGroup
	var wonToken string
	var mu sync.Mutex
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			resp, redeemErr := kitSvc.RedeemKitCode(RedeemLabPhysicalKitInput{
				Code:     sampleCode,
				DeviceID: fmt.Sprintf("device-race-%02d", idx),
			})
			if redeemErr == nil && resp != nil && resp.Active {
				atomic.AddInt32(&successCount, 1)
				mu.Lock()
				wonToken = resp.LabToken
				mu.Unlock()
				return
			}
			if errors.Is(redeemErr, ErrLabKitCodeAlreadyUsed) {
				atomic.AddInt32(&alreadyUsedCount, 1)
			}
		}(i)
	}
	wg.Wait()
	if successCount != 1 {
		t.Fatalf("expected exactly 1 concurrent winner, got %d (alreadyUsed=%d)", successCount, alreadyUsedCount)
	}
	status, err := entSvc.GetStatus(wonToken)
	if err != nil || !status.Active {
		t.Fatalf("expected active entitlement from redeemed kit token, err=%v status=%+v", err, status)
	}

	// 5. 作废批次后，第二枚未用盒码不可再核销
	secondCode := strings.Split(lines[2], ",")[4]
	if err := kitSvc.AdminVoidBatch(batch.ID); err != nil {
		t.Fatalf("AdminVoidBatch failed: %v", err)
	}
	if _, err := kitSvc.RedeemKitCode(RedeemLabPhysicalKitInput{
		Code:     secondCode,
		DeviceID: "device-after-void",
	}); !errors.Is(err, ErrLabKitCodeVoid) {
		t.Fatalf("expected ErrLabKitCodeVoid after voiding batch, got %v", err)
	}
}

func TestLabSchoolLicenseGatedByFeatureFlag(t *testing.T) {
	_, entSvc, settingSvc, _ := setupLabPhase3Test(t)

	// 1. 后台可提前预建 120 台设备白名单的校级授权码（即便 school_license_enabled=false）
	item, err := entSvc.AdminManualGrant(AdminManualGrantLabInput{
		PlanSlug:     LabPlanSlugYearAll,
		LicenseType:  models.LabEntitlementLicenseSchool,
		SchoolName:   "示范实验小学科学教研组",
		ValidityMode: LabValidityModeDurationDays,
		DurationDays: 365,
		MaxDevices:   120,
		Note:         "校级授权预埋测试",
	})
	if err != nil {
		t.Fatalf("AdminManualGrant school failed: %v", err)
	}
	if item.LicenseType != models.LabEntitlementLicenseSchool || item.MaxDevices != 120 || item.SchoolName != "示范实验小学科学教研组" {
		t.Fatalf("unexpected school entitlement item: %+v", item)
	}

	// 2. 默认 school_license_enabled=false：前台激活该校级授权码返回 ErrLabFeatureDisabled
	if _, err := entSvc.Redeem(LabRedeemInput{
		Code:     item.Code,
		DeviceID: "school-tablet-01",
	}); !errors.Is(err, ErrLabFeatureDisabled) {
		t.Fatalf("expected ErrLabFeatureDisabled when school_license_enabled=false, got %v", err)
	}

	// 3. 后台开启 school_license_enabled=true：前台可正常激活并返回校名，且支持超过 20 台设备白名单
	if _, err := SaveLabFeatureFlagsToSetting(settingSvc, LabFeatureFlags{
		TeacherRewardCouponEnabled: true,
		SchoolLicenseEnabled:       true,
	}); err != nil {
		t.Fatalf("SaveLabFeatureFlagsToSetting failed: %v", err)
	}
	resp, err := entSvc.Redeem(LabRedeemInput{
		Code:     item.Code,
		DeviceID: "school-tablet-01",
	})
	if err != nil || !resp.Active || resp.LicenseType != models.LabEntitlementLicenseSchool || resp.SchoolName != "示范实验小学科学教研组" {
		t.Fatalf("expected active school entitlement, err=%v resp=%+v", err, resp)
	}
}
