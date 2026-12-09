package service

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/repository"
)

var (
	ErrLabKitInvalid         = errors.New("lab physical kit invalid")
	ErrLabKitBatchNotFound   = errors.New("lab physical kit batch not found")
	ErrLabKitCodeNotFound    = errors.New("lab physical kit code not found")
	ErrLabKitCodeAlreadyUsed = errors.New("lab physical kit code already used")
	ErrLabKitCodeVoid        = errors.New("lab physical kit code void")
)

// LabPhysicalKitService 实体同步实验盒一物一码制码、导出印刷 CSV 与并发防重核销服务
type LabPhysicalKitService struct {
	kitRepo        repository.LabPhysicalKitRepository
	labRepo        repository.LabEntitlementRepository
	entitlementSvc *LabEntitlementService
	settingService *SettingService
	now            func() time.Time
}

func NewLabPhysicalKitService(
	kitRepo repository.LabPhysicalKitRepository,
	labRepo repository.LabEntitlementRepository,
	entitlementSvc *LabEntitlementService,
	settingService *SettingService,
) *LabPhysicalKitService {
	return &LabPhysicalKitService{
		kitRepo:        kitRepo,
		labRepo:        labRepo,
		entitlementSvc: entitlementSvc,
		settingService: settingService,
		now:            func() time.Time { return time.Now().UTC() },
	}
}

type AdminCreateKitBatchInput struct {
	Title        string `json:"title"`
	KitSKU       string `json:"kit_sku"`
	GradeTerm    string `json:"grade_term"`
	PlanSlug     string `json:"plan_slug"`
	ValidityDays int    `json:"validity_days"`
	MaxDevices   int    `json:"max_devices"`
	TotalCount   int    `json:"total_count"`
	Note         string `json:"note"`
}

type AdminKitBatchItem struct {
	ID            uint   `json:"id"`
	BatchNo       string `json:"batch_no"`
	Title         string `json:"title"`
	KitSKU        string `json:"kit_sku"`
	GradeTerm     string `json:"grade_term"`
	PlanSlug      string `json:"plan_slug"`
	ValidityDays  int    `json:"validity_days"`
	MaxDevices    int    `json:"max_devices"`
	TotalCount    int    `json:"total_count"`
	RedeemedCount int    `json:"redeemed_count"`
	Status        string `json:"status"`
	Note          string `json:"note"`
	CreatedAt     string `json:"created_at"`
}

type RedeemLabPhysicalKitInput struct {
	Code     string `json:"code"`
	DeviceID string `json:"device_id"`
	WxOpenID string `json:"wx_openid"`
	WxTS     string `json:"wx_ts"`
	WxSig    string `json:"wx_sig"`
}

// AdminCreateBatch 批量生成一物一码（1~5000 枚/批）
func (s *LabPhysicalKitService) AdminCreateBatch(in AdminCreateKitBatchInput) (*AdminKitBatchItem, error) {
	if s == nil || s.kitRepo == nil {
		return nil, ErrLabKitInvalid
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, ErrLabKitInvalid
	}
	if in.TotalCount < 1 || in.TotalCount > 5000 {
		return nil, ErrLabKitInvalid
	}
	planSlug := strings.ToLower(strings.TrimSpace(in.PlanSlug))
	if planSlug == "" {
		planSlug = LabPlanSlugYearAll
	}
	if !strings.HasPrefix(planSlug, LabSKUCodePrefix) {
		return nil, ErrLabKitInvalid
	}
	validDays := in.ValidityDays
	if validDays <= 0 {
		validDays = 365
	}
	if validDays < 30 || validDays > 3650 {
		return nil, ErrLabKitInvalid
	}
	maxDevices := in.MaxDevices
	if maxDevices <= 0 {
		maxDevices = 3
	}
	if maxDevices > 10 {
		maxDevices = 10
	}

	now := s.now().UTC()
	suffix, err := generateTaskCode(4)
	if err != nil {
		return nil, err
	}
	batchNo := fmt.Sprintf("KIT%s-%s", now.Format("20060102"), suffix)

	seen := make(map[string]struct{}, in.TotalCount)
	codes := make([]models.LabPhysicalKitCode, 0, in.TotalCount)
	for len(codes) < in.TotalCount {
		partA, errA := generateTaskCode(4)
		partB, errB := generateTaskCode(4)
		if errA != nil || errB != nil {
			return nil, errors.New("failed to generate random kit code")
		}
		code := fmt.Sprintf("BKKIT-%s-%s", partA, partB)
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}
		codes = append(codes, models.LabPhysicalKitCode{
			Code:      code,
			Status:    models.LabPhysicalKitCodeStatusUnused,
			CreatedAt: now,
			UpdatedAt: now,
		})
	}

	batch := &models.LabPhysicalKitBatch{
		BatchNo:       batchNo,
		Title:         title,
		KitSKU:        strings.TrimSpace(in.KitSKU),
		GradeTerm:     strings.TrimSpace(in.GradeTerm),
		PlanSlug:      planSlug,
		ValidityDays:  validDays,
		MaxDevices:    maxDevices,
		TotalCount:    len(codes),
		RedeemedCount: 0,
		Status:        models.LabPhysicalKitBatchStatusActive,
		Note:          strings.TrimSpace(in.Note),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.kitRepo.CreateBatchWithCodes(batch, codes); err != nil {
		return nil, err
	}
	return toAdminKitBatchItem(batch), nil
}

func (s *LabPhysicalKitService) AdminListBatches(page, pageSize int) ([]AdminKitBatchItem, int64, error) {
	if s == nil || s.kitRepo == nil {
		return []AdminKitBatchItem{}, 0, nil
	}
	rows, total, err := s.kitRepo.ListBatches(page, pageSize)
	if err != nil {
		return nil, 0, err
	}
	out := make([]AdminKitBatchItem, 0, len(rows))
	for i := range rows {
		out = append(out, *toAdminKitBatchItem(&rows[i]))
	}
	return out, total, nil
}

// AdminExportBatchCSV 导出工厂贴码印刷专用 UTF-8 BOM CSV（含每枚一物一码扫码直达链接）
func (s *LabPhysicalKitService) AdminExportBatchCSV(batchID uint) ([]byte, string, error) {
	if s == nil || s.kitRepo == nil || batchID == 0 {
		return nil, "", ErrLabKitInvalid
	}
	batch, err := s.kitRepo.GetBatchByID(batchID)
	if err != nil {
		return nil, "", err
	}
	if batch == nil {
		return nil, "", ErrLabKitBatchNotFound
	}
	codes, err := s.kitRepo.ListCodesByBatchID(batch.ID)
	if err != nil {
		return nil, "", err
	}

	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"批次号", "实验盒名称", "实验盒SKU", "适用年级", "一物一码核销码", "状态", "盒内二维码直达链接"})
	for _, c := range codes {
		qrURL := fmt.Sprintf("%s?kit=%s", LabPlayBaseURL, c.Code)
		_ = w.Write([]string{
			sanitizeLabCSVCell(batch.BatchNo),
			sanitizeLabCSVCell(batch.Title),
			sanitizeLabCSVCell(batch.KitSKU),
			sanitizeLabCSVCell(batch.GradeTerm),
			sanitizeLabCSVCell(c.Code),
			c.Status,
			qrURL,
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), fmt.Sprintf("beikexiang-kit-%s.csv", batch.BatchNo), nil
}

func (s *LabPhysicalKitService) AdminVoidBatch(batchID uint) error {
	if s == nil || s.kitRepo == nil || batchID == 0 {
		return ErrLabKitInvalid
	}
	batch, err := s.kitRepo.GetBatchByID(batchID)
	if err != nil {
		return err
	}
	if batch == nil {
		return ErrLabKitBatchNotFound
	}
	return s.kitRepo.VoidBatch(batch.ID, s.now().UTC())
}

// RedeemKitCode 盒内一物一码扫码核销：严格受 physical_kit_redeem_enabled 总控开关约束，原子防重并发安全
func (s *LabPhysicalKitService) RedeemKitCode(in RedeemLabPhysicalKitInput) (*LabEntitlementResp, error) {
	if s == nil || s.kitRepo == nil || s.labRepo == nil || s.entitlementSvc == nil {
		return nil, ErrLabKitInvalid
	}
	flags := LoadLabFeatureFlagsFromSetting(s.settingService)
	if !flags.PhysicalKitRedeemEnabled {
		return nil, ErrLabFeatureDisabled
	}

	code := strings.ToUpper(strings.TrimSpace(in.Code))
	deviceID := strings.TrimSpace(in.DeviceID)
	if code == "" || len(deviceID) < 6 || len(deviceID) > 128 {
		return nil, ErrLabKitInvalid
	}

	kitCode, err := s.kitRepo.GetCodeByCode(code)
	if err != nil {
		return nil, err
	}
	if kitCode == nil {
		return nil, ErrLabKitCodeNotFound
	}
	if kitCode.Status == models.LabPhysicalKitCodeStatusVoid {
		return nil, ErrLabKitCodeVoid
	}
	if kitCode.Status == models.LabPhysicalKitCodeStatusRedeemed {
		return nil, ErrLabKitCodeAlreadyUsed
	}

	batch, err := s.kitRepo.GetBatchByID(kitCode.BatchID)
	if err != nil {
		return nil, err
	}
	if batch == nil || batch.Status != models.LabPhysicalKitBatchStatusActive {
		return nil, ErrLabKitCodeVoid
	}

	rule, _ := s.entitlementSvc.resolvePlanRule(batch.PlanSlug)
	scope := cloneJSON(rule.Scope)
	if len(scope) == 0 {
		scope = models.JSON{
			"all_lessons": true,
			"features":    []string{"preview", "review", "quiz", "mock_exam", "pdf_pack"},
			"pdf_pack":    true,
		}
	}
	if batch.GradeTerm != "" && !strings.Contains(batch.GradeTerm, "全") {
		scope["all_lessons"] = false
		scope["grade_terms"] = []string{batch.GradeTerm}
	}

	now := s.now().UTC()
	exp := now.AddDate(0, 0, batch.ValidityDays)
	entCode, err := generateUniqueLabCode(s.labRepo)
	if err != nil {
		return nil, err
	}

	ent := &models.LabEntitlement{
		Code:             entCode,
		PlanSlug:         batch.PlanSlug,
		LicenseType:      models.LabEntitlementLicenseFamily,
		ScopeJSON:        scope,
		ExpiresAt:        &exp,
		MaxDevices:       batch.MaxDevices,
		BoundDevicesJSON: models.JSON{"devices": []interface{}{}},
		ProgressJSON:     models.JSON{},
		Source:           models.LabEntitlementSourceKit,
		Note:             fmt.Sprintf("实体实验盒核销 %s (%s)", batch.BatchNo, kitCode.Code),
		Status:           models.LabEntitlementStatusActive,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := s.labRepo.Create(ent); err != nil {
		return nil, err
	}

	claimed, err := s.kitRepo.ClaimCodeAtomically(kitCode.ID, batch.ID, ent.ID, now)
	if err != nil {
		_ = s.labRepo.UpdateFields(ent.ID, map[string]interface{}{"status": models.LabEntitlementStatusRevoked})
		return nil, err
	}
	if !claimed {
		_ = s.labRepo.UpdateFields(ent.ID, map[string]interface{}{"status": models.LabEntitlementStatusRevoked})
		return nil, ErrLabKitCodeAlreadyUsed
	}

	verifiedOpenID := ""
	if openID := strings.TrimSpace(in.WxOpenID); openID != "" {
		if s.entitlementSvc.VerifyWechatOpenIDProof(openID, in.WxTS, in.WxSig) {
			verifiedOpenID = openID
		}
	}
	return s.entitlementSvc.activateEntitlementForDevice(ent, deviceID, verifiedOpenID)
}

func toAdminKitBatchItem(b *models.LabPhysicalKitBatch) *AdminKitBatchItem {
	return &AdminKitBatchItem{
		ID:            b.ID,
		BatchNo:       b.BatchNo,
		Title:         b.Title,
		KitSKU:        b.KitSKU,
		GradeTerm:     b.GradeTerm,
		PlanSlug:      b.PlanSlug,
		ValidityDays:  b.ValidityDays,
		MaxDevices:    b.MaxDevices,
		TotalCount:    b.TotalCount,
		RedeemedCount: b.RedeemedCount,
		Status:        b.Status,
		Note:          b.Note,
		CreatedAt:     b.CreatedAt.UTC().Format(time.RFC3339),
	}
}
