package repository

import (
	"errors"
	"strings"

	"github.com/dujiao-next/internal/models"

	"gorm.io/gorm"
)

// LabEntitlementRepository 小备科学实验室权益数据访问接口
type LabEntitlementRepository interface {
	Create(item *models.LabEntitlement) error
	GetByID(id uint) (*models.LabEntitlement, error)
	GetByCode(code string) (*models.LabEntitlement, error)
	GetByOrderID(orderID uint) (*models.LabEntitlement, error)
	GetByOrderNo(orderNo string) (*models.LabEntitlement, error)
	UpdateFields(id uint, updates map[string]interface{}) error
	Transaction(fn func(tx *gorm.DB) error) error
	WithTx(tx *gorm.DB) *GormLabEntitlementRepository
}

// GormLabEntitlementRepository GORM 实现
type GormLabEntitlementRepository struct {
	BaseRepository
}

// NewLabEntitlementRepository 创建权益仓库
func NewLabEntitlementRepository(db *gorm.DB) *GormLabEntitlementRepository {
	return &GormLabEntitlementRepository{BaseRepository: BaseRepository{db: db}}
}

// WithTx 绑定事务
func (r *GormLabEntitlementRepository) WithTx(tx *gorm.DB) *GormLabEntitlementRepository {
	if tx == nil {
		return r
	}
	return &GormLabEntitlementRepository{BaseRepository: BaseRepository{db: tx}}
}

// Create 创建权益记录
func (r *GormLabEntitlementRepository) Create(item *models.LabEntitlement) error {
	if item == nil {
		return errors.New("lab entitlement is nil")
	}
	return r.db.Create(item).Error
}

// GetByID 根据主键查询
func (r *GormLabEntitlementRepository) GetByID(id uint) (*models.LabEntitlement, error) {
	if id == 0 {
		return nil, nil
	}
	var item models.LabEntitlement
	if err := r.db.First(&item, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &item, nil
}

// GetByCode 根据激活码查询
func (r *GormLabEntitlementRepository) GetByCode(code string) (*models.LabEntitlement, error) {
	normalized := strings.ToUpper(strings.TrimSpace(code))
	if normalized == "" {
		return nil, nil
	}
	var item models.LabEntitlement
	if err := r.db.Where("code = ?", normalized).First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &item, nil
}

// GetByOrderID 根据订单 ID 查询
func (r *GormLabEntitlementRepository) GetByOrderID(orderID uint) (*models.LabEntitlement, error) {
	if orderID == 0 {
		return nil, nil
	}
	var item models.LabEntitlement
	if err := r.db.Where("order_id = ?", orderID).First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &item, nil
}

// GetByOrderNo 根据订单编号查询
func (r *GormLabEntitlementRepository) GetByOrderNo(orderNo string) (*models.LabEntitlement, error) {
	normalized := strings.TrimSpace(orderNo)
	if normalized == "" {
		return nil, nil
	}
	var item models.LabEntitlement
	if err := r.db.Where("order_no = ?", normalized).First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &item, nil
}

// UpdateFields 按 ID 更新指定字段
func (r *GormLabEntitlementRepository) UpdateFields(id uint, updates map[string]interface{}) error {
	if id == 0 || len(updates) == 0 {
		return nil
	}
	return r.db.Model(&models.LabEntitlement{}).Where("id = ?", id).Updates(updates).Error
}
