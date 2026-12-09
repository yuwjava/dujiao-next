package models

import (
	"time"

	"gorm.io/gorm"
)

const (
	LabPhysicalKitBatchStatusActive = "active"
	LabPhysicalKitBatchStatusVoid   = "void"

	LabPhysicalKitCodeStatusUnused   = "unused"
	LabPhysicalKitCodeStatusRedeemed = "redeemed"
	LabPhysicalKitCodeStatusVoid     = "void"
)

// LabPhysicalKitBatch 实体同步实验盒一物一码制码批次表（受 physical_kit_redeem_enabled 总控开关约束，默认暂缓上线）
type LabPhysicalKitBatch struct {
	ID            uint           `gorm:"primarykey" json:"id"`
	BatchNo       string         `gorm:"uniqueIndex;size:32;not null" json:"batch_no"`
	Title         string         `gorm:"size:120;not null" json:"title"`
	KitSKU        string         `gorm:"index;size:64;default:''" json:"kit_sku"`
	GradeTerm     string         `gorm:"size:40;default:''" json:"grade_term"`
	PlanSlug      string         `gorm:"size:64;not null" json:"plan_slug"`
	ValidityDays  int            `gorm:"not null;default:365" json:"validity_days"`
	MaxDevices    int            `gorm:"not null;default:3" json:"max_devices"`
	TotalCount    int            `gorm:"not null;default:0" json:"total_count"`
	RedeemedCount int            `gorm:"not null;default:0" json:"redeemed_count"`
	Status        string         `gorm:"size:20;not null;default:'active'" json:"status"`
	Note          string         `gorm:"size:255;default:''" json:"note"`
	CreatedAt     time.Time      `gorm:"index" json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
	DeletedAt     gorm.DeletedAt `gorm:"index" json:"-"`
}

func (LabPhysicalKitBatch) TableName() string {
	return "lab_physical_kit_batches"
}

// LabPhysicalKitCode 实体实验盒一物一码单枚防重核销码表
type LabPhysicalKitCode struct {
	ID                    uint           `gorm:"primarykey" json:"id"`
	BatchID               uint           `gorm:"index;not null" json:"batch_id"`
	Code                  string         `gorm:"uniqueIndex;size:32;not null" json:"code"`
	Status                string         `gorm:"index;size:20;not null;default:'unused'" json:"status"`
	RedeemedEntitlementID *uint          `gorm:"index" json:"redeemed_entitlement_id,omitempty"`
	RedeemedAt            *time.Time     `json:"redeemed_at,omitempty"`
	CreatedAt             time.Time      `json:"created_at"`
	UpdatedAt             time.Time      `json:"updated_at"`
	DeletedAt             gorm.DeletedAt `gorm:"index" json:"-"`
}

func (LabPhysicalKitCode) TableName() string {
	return "lab_physical_kit_codes"
}
