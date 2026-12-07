package models

import (
	"time"

	"gorm.io/gorm"
)

const (
	LabEntitlementStatusActive  = "active"
	LabEntitlementStatusRevoked = "revoked"
)

// LabEntitlement 小备科学实验室会员权益表
type LabEntitlement struct {
	ID               uint           `gorm:"primarykey" json:"id"`
	Code             string         `gorm:"uniqueIndex;size:32;not null" json:"code"`
	OrderID          uint           `gorm:"uniqueIndex;not null" json:"order_id"`
	OrderNo          string         `gorm:"index;size:64;not null" json:"order_no"`
	PlanSlug         string         `gorm:"size:64;not null" json:"plan_slug"`
	ScopeJSON        JSON           `gorm:"type:json;not null" json:"scope"`
	ExpiresAt        time.Time      `gorm:"index;not null" json:"expires_at"`
	MaxDevices       int            `gorm:"not null;default:3" json:"max_devices"`
	BoundDevicesJSON JSON           `gorm:"type:json" json:"-"`
	ProgressJSON     JSON           `gorm:"type:json" json:"progress"`
	WxOpenID         string         `gorm:"index;size:64;default:''" json:"-"`
	Status           string         `gorm:"size:20;not null;default:'active'" json:"status"`
	CreatedAt        time.Time      `gorm:"index" json:"created_at"`
	UpdatedAt        time.Time      `gorm:"index" json:"updated_at"`
	DeletedAt        gorm.DeletedAt `gorm:"index" json:"-"`
}

// TableName 指定表名
func (LabEntitlement) TableName() string {
	return "lab_entitlements"
}
