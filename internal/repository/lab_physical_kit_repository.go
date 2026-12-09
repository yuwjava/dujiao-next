package repository

import (
	"errors"
	"strings"
	"time"

	"github.com/dujiao-next/internal/models"

	"gorm.io/gorm"
)

// LabPhysicalKitRepository 实体实验盒一物一码仓储接口
type LabPhysicalKitRepository interface {
	CreateBatchWithCodes(batch *models.LabPhysicalKitBatch, codes []models.LabPhysicalKitCode) error
	ListBatches(page, pageSize int) ([]models.LabPhysicalKitBatch, int64, error)
	GetBatchByID(id uint) (*models.LabPhysicalKitBatch, error)
	ListCodesByBatchID(batchID uint) ([]models.LabPhysicalKitCode, error)
	GetCodeByCode(code string) (*models.LabPhysicalKitCode, error)
	ClaimCodeAtomically(codeID, batchID, entitlementID uint, redeemedAt time.Time) (bool, error)
	VoidBatch(batchID uint, now time.Time) error
}

// GormLabPhysicalKitRepository GORM 实现
type GormLabPhysicalKitRepository struct {
	BaseRepository
}

func NewLabPhysicalKitRepository(db *gorm.DB) *GormLabPhysicalKitRepository {
	return &GormLabPhysicalKitRepository{BaseRepository: BaseRepository{db: db}}
}

func (r *GormLabPhysicalKitRepository) CreateBatchWithCodes(batch *models.LabPhysicalKitBatch, codes []models.LabPhysicalKitCode) error {
	if batch == nil {
		return errors.New("kit batch is nil")
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(batch).Error; err != nil {
			return err
		}
		if len(codes) == 0 {
			return nil
		}
		for i := range codes {
			codes[i].BatchID = batch.ID
		}
		return tx.CreateInBatches(codes, 200).Error
	})
}

func (r *GormLabPhysicalKitRepository) ListBatches(page, pageSize int) ([]models.LabPhysicalKitBatch, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	var total int64
	if err := r.db.Model(&models.LabPhysicalKitBatch{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var list []models.LabPhysicalKitBatch
	if err := r.db.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error; err != nil {
		return nil, 0, err
	}
	return list, total, nil
}

func (r *GormLabPhysicalKitRepository) GetBatchByID(id uint) (*models.LabPhysicalKitBatch, error) {
	if id == 0 {
		return nil, nil
	}
	var batch models.LabPhysicalKitBatch
	if err := r.db.First(&batch, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &batch, nil
}

func (r *GormLabPhysicalKitRepository) ListCodesByBatchID(batchID uint) ([]models.LabPhysicalKitCode, error) {
	if batchID == 0 {
		return nil, nil
	}
	var codes []models.LabPhysicalKitCode
	if err := r.db.Where("batch_id = ?", batchID).Order("id ASC").Find(&codes).Error; err != nil {
		return nil, err
	}
	return codes, nil
}

func (r *GormLabPhysicalKitRepository) GetCodeByCode(code string) (*models.LabPhysicalKitCode, error) {
	normalized := strings.ToUpper(strings.TrimSpace(code))
	if normalized == "" {
		return nil, nil
	}
	var item models.LabPhysicalKitCode
	if err := r.db.Where("code = ?", normalized).First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &item, nil
}

// ClaimCodeAtomically 原子核销单枚一物一码（高并发下确保每枚盒码仅能成功核销一次）
func (r *GormLabPhysicalKitRepository) ClaimCodeAtomically(codeID, batchID, entitlementID uint, redeemedAt time.Time) (bool, error) {
	var claimed bool
	err := r.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&models.LabPhysicalKitCode{}).
			Where("id = ? AND status = ?", codeID, models.LabPhysicalKitCodeStatusUnused).
			Updates(map[string]interface{}{
				"status":                  models.LabPhysicalKitCodeStatusRedeemed,
				"redeemed_entitlement_id": entitlementID,
				"redeemed_at":             redeemedAt.UTC(),
				"updated_at":              redeemedAt.UTC(),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			claimed = false
			return nil
		}
		if err := tx.Model(&models.LabPhysicalKitBatch{}).
			Where("id = ?", batchID).
			Updates(map[string]interface{}{
				"redeemed_count": gorm.Expr("redeemed_count + 1"),
				"updated_at":     redeemedAt.UTC(),
			}).Error; err != nil {
			return err
		}
		claimed = true
		return nil
	})
	return claimed, err
}

func (r *GormLabPhysicalKitRepository) VoidBatch(batchID uint, now time.Time) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.LabPhysicalKitBatch{}).
			Where("id = ?", batchID).
			Updates(map[string]interface{}{
				"status":     models.LabPhysicalKitBatchStatusVoid,
				"updated_at": now.UTC(),
			}).Error; err != nil {
			return err
		}
		return tx.Model(&models.LabPhysicalKitCode{}).
			Where("batch_id = ? AND status = ?", batchID, models.LabPhysicalKitCodeStatusUnused).
			Updates(map[string]interface{}{
				"status":     models.LabPhysicalKitCodeStatusVoid,
				"updated_at": now.UTC(),
			}).Error
	})
}
