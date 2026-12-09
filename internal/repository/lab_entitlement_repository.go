package repository

import (
	"errors"
	"strings"

	"github.com/dujiao-next/internal/models"

	"gorm.io/gorm"
)

// LabEntitlementListFilter 管理端权益列表筛选条件
type LabEntitlementListFilter struct {
	Keyword  string
	PlanSlug string
	Status   string
	Page     int
	PageSize int
}

// LabEntitlementRepository 小备科学实验室权益数据访问接口
type LabEntitlementRepository interface {
	Create(item *models.LabEntitlement) error
	GetByID(id uint) (*models.LabEntitlement, error)
	GetByCode(code string) (*models.LabEntitlement, error)
	GetByOrderID(orderID uint) (*models.LabEntitlement, error)
	GetByOrderNo(orderNo string) (*models.LabEntitlement, error)
	ListActiveByWxOpenID(openID string) ([]models.LabEntitlement, error)
	ListActiveByEmail(email string) ([]models.LabEntitlement, error)
	FindOrderByOrderNoAndGuestEmail(orderNo, email string) (*models.Order, error)
	ListPaidOrdersByGuestEmail(email string, limit int) ([]models.Order, error)
	ListAdmin(filter LabEntitlementListFilter) ([]models.LabEntitlement, int64, error)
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

// ListActiveByWxOpenID 按微信 OpenID 查询有效权益列表（最新优先）
func (r *GormLabEntitlementRepository) ListActiveByWxOpenID(openID string) ([]models.LabEntitlement, error) {
	normalized := strings.TrimSpace(openID)
	if normalized == "" {
		return nil, nil
	}
	var items []models.LabEntitlement
	if err := r.db.Where("wx_open_id = ? AND status = ?", normalized, models.LabEntitlementStatusActive).
		Order("id DESC").
		Limit(20).
		Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

// ListActiveByEmail 按邮箱查询有效权益列表（最新优先）
func (r *GormLabEntitlementRepository) ListActiveByEmail(email string) ([]models.LabEntitlement, error) {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" {
		return nil, nil
	}
	var items []models.LabEntitlement
	if err := r.db.Where("LOWER(email) = ? AND status = ?", normalized, models.LabEntitlementStatusActive).
		Order("id DESC").
		Limit(20).
		Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

// FindOrderByOrderNoAndGuestEmail 按订单号与游客邮箱查找顶层订单（预加载订单项与子订单）
func (r *GormLabEntitlementRepository) FindOrderByOrderNoAndGuestEmail(orderNo, email string) (*models.Order, error) {
	normalizedOrderNo := strings.TrimSpace(orderNo)
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	if normalizedOrderNo == "" || normalizedEmail == "" {
		return nil, nil
	}
	var order models.Order
	err := r.db.
		Preload("Items").
		Preload("Children").
		Preload("Children.Items").
		Where("order_no = ? AND LOWER(guest_email) = ? AND parent_id IS NULL", normalizedOrderNo, normalizedEmail).
		First(&order).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &order, nil
}

// ListPaidOrdersByGuestEmail 按游客邮箱查找近期已付款/已履约的顶层订单（兼容旧单补录或重发邮件）
func (r *GormLabEntitlementRepository) ListPaidOrdersByGuestEmail(email string, limit int) ([]models.Order, error) {
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	if normalizedEmail == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	var orders []models.Order
	err := r.db.
		Preload("Items").
		Preload("Children").
		Preload("Children.Items").
		Where("LOWER(guest_email) = ? AND parent_id IS NULL AND status IN ?", normalizedEmail, []string{
			"paid", "fulfilling", "partially_delivered", "delivered", "completed",
		}).
		Order("id DESC").
		Limit(limit).
		Find(&orders).Error
	if err != nil {
		return nil, err
	}
	return orders, nil
}

// ListAdmin 管理端分页与筛选查询
func (r *GormLabEntitlementRepository) ListAdmin(filter LabEntitlementListFilter) ([]models.LabEntitlement, int64, error) {
	query := r.db.Model(&models.LabEntitlement{})
	if kw := strings.TrimSpace(filter.Keyword); kw != "" {
		like := "%" + strings.ToLower(kw) + "%"
		query = query.Where("LOWER(code) LIKE ? OR LOWER(order_no) LIKE ? OR LOWER(email) LIKE ? OR LOWER(note) LIKE ? OR LOWER(school_name) LIKE ?", like, like, like, like, like)
	}
	if slug := strings.TrimSpace(filter.PlanSlug); slug != "" {
		query = query.Where("plan_slug = ?", slug)
	}
	if status := strings.ToLower(strings.TrimSpace(filter.Status)); status != "" {
		query = query.Where("status = ?", status)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}

	var items []models.LabEntitlement
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// UpdateFields 按 ID 更新指定字段
func (r *GormLabEntitlementRepository) UpdateFields(id uint, updates map[string]interface{}) error {
	if id == 0 || len(updates) == 0 {
		return nil
	}
	return r.db.Model(&models.LabEntitlement{}).Where("id = ?", id).Updates(updates).Error
}
