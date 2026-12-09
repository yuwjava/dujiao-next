package service

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/dujiao-next/internal/constants"
)

const (
	SettingKeyLabFeatureFlags            = "lab_feature_flags"
	SettingKeyLabTeacherRewardRule       = "lab_teacher_reward_rule"
	SettingKeyLabTeacherAnnualPassConfig = "lab_teacher_annual_pass_config"
)

// LabFeatureFlags 数字实验室全局商业功能灰度总控开关
// 默认关闭暂缓上线的年卡、实物盒一物一码与校级授权，后台随时可一键开启。
type LabFeatureFlags struct {
	TeacherRewardCouponEnabled bool `json:"teacher_reward_coupon_enabled"`
	TeacherAnnualPassEnabled   bool `json:"teacher_annual_pass_enabled"`
	PhysicalKitRedeemEnabled   bool `json:"physical_kit_redeem_enabled"`
	SchoolLicenseEnabled       bool `json:"school_license_enabled"`
}

// DefaultLabFeatureFlags 返回默认开关：仅开启教师任务码奖励券，其余三项默认关闭
func DefaultLabFeatureFlags() LabFeatureFlags {
	return LabFeatureFlags{
		TeacherRewardCouponEnabled: true,
		TeacherAnnualPassEnabled:   false,
		PhysicalKitRedeemEnabled:   false,
		SchoolLicenseEnabled:       false,
	}
}

// LabTeacherRewardRule 教师 72h 班级任务码达标奖励商城优惠券规则（全参数可后台动态配置，无硬编码面额）
type LabTeacherRewardRule struct {
	Enabled            bool    `json:"enabled"`
	Threshold          int     `json:"threshold"`
	CouponType         string  `json:"coupon_type"`          // fixed | percent
	CouponValue        float64 `json:"coupon_value"`         // 固定金额（元）或百分比折扣数值（如 15 表示减 15%）
	MinAmount          float64 `json:"min_amount"`           // 满减门槛（0 表示无门槛）
	MaxDiscount        float64 `json:"max_discount"`         // 百分比券最大优惠封顶（0 表示不封顶）
	ValidDays          int     `json:"valid_days"`           // 有效期天数（1~365）
	ScopeType          string  `json:"scope_type"`           // all | product
	ScopeRefIDs        []uint  `json:"scope_ref_ids"`        // scope_type=product 时指定的商品 ID 集合
	DailyIssueLimit    int     `json:"daily_issue_limit"`    // 全站每日自动发券上限（0 表示不限制）
	MinCorrectRequired int     `json:"min_correct_required"` // 有效学号至少答对题数（防空提交刷券）
	DisplayTitle       string  `json:"display_title"`        // 支持 {{threshold}} 占位符
	DisplayDesc        string  `json:"display_desc"`
	ShopCTAURL         string  `json:"shop_cta_url"`
}

// DefaultLabTeacherRewardRule 返回默认教师激励券配置（可通过后台随时修改金额/门槛/折扣/开关）
func DefaultLabTeacherRewardRule() LabTeacherRewardRule {
	return LabTeacherRewardRule{
		Enabled:            true,
		Threshold:          15,
		CouponType:         constants.CouponTypeFixed,
		CouponValue:        5.00,
		MinAmount:          0,
		MaxDiscount:        0,
		ValidDays:          30,
		ScopeType:          constants.ScopeTypeAll,
		ScopeRefIDs:        []uint{},
		DailyIssueLimit:    50,
		MinCorrectRequired: 1,
		DisplayTitle:       "本班满 {{threshold}} 位同学完成复习，自动解锁教师专属课件券",
		DisplayDesc:        "达标后系统自动生成一张一次性商城优惠码，可用于备课箱商城抵扣配套课件与逐字稿。",
		ShopCTAURL:         "https://shop.beikevip.site/",
	}
}

// NormalizeLabTeacherRewardRule 清洗并校准教师奖励规则参数
func NormalizeLabTeacherRewardRule(in LabTeacherRewardRule) LabTeacherRewardRule {
	def := DefaultLabTeacherRewardRule()
	out := in

	if out.Threshold < 1 {
		out.Threshold = 1
	}
	if out.Threshold > LabClassTaskMaxSeatNo {
		out.Threshold = LabClassTaskMaxSeatNo
	}

	out.CouponType = strings.ToLower(strings.TrimSpace(out.CouponType))
	if out.CouponType != constants.CouponTypeFixed && out.CouponType != constants.CouponTypePercent {
		out.CouponType = constants.CouponTypeFixed
	}

	if math.IsNaN(out.CouponValue) || math.IsInf(out.CouponValue, 0) || out.CouponValue <= 0 {
		out.CouponValue = def.CouponValue
	}
	out.CouponValue = math.Round(out.CouponValue*100) / 100
	if out.CouponType == constants.CouponTypePercent && out.CouponValue > 99 {
		out.CouponValue = 99
	}

	if math.IsNaN(out.MinAmount) || math.IsInf(out.MinAmount, 0) || out.MinAmount < 0 {
		out.MinAmount = 0
	}
	out.MinAmount = math.Round(out.MinAmount*100) / 100

	if math.IsNaN(out.MaxDiscount) || math.IsInf(out.MaxDiscount, 0) || out.MaxDiscount < 0 {
		out.MaxDiscount = 0
	}
	out.MaxDiscount = math.Round(out.MaxDiscount*100) / 100

	if out.ValidDays < 1 {
		out.ValidDays = def.ValidDays
	}
	if out.ValidDays > 365 {
		out.ValidDays = 365
	}

	out.ScopeType = strings.ToLower(strings.TrimSpace(out.ScopeType))
	if out.ScopeType != constants.ScopeTypeAll && out.ScopeType != constants.ScopeTypeProduct {
		out.ScopeType = constants.ScopeTypeAll
	}
	cleanIDs := make([]uint, 0, len(out.ScopeRefIDs))
	seen := make(map[uint]struct{}, len(out.ScopeRefIDs))
	for _, id := range out.ScopeRefIDs {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		cleanIDs = append(cleanIDs, id)
	}
	out.ScopeRefIDs = cleanIDs
	if out.ScopeType == constants.ScopeTypeProduct && len(out.ScopeRefIDs) == 0 {
		out.ScopeType = constants.ScopeTypeAll
	}

	if out.DailyIssueLimit < 0 {
		out.DailyIssueLimit = 0
	}
	if out.DailyIssueLimit > 10000 {
		out.DailyIssueLimit = 10000
	}

	if out.MinCorrectRequired < 0 {
		out.MinCorrectRequired = 0
	}
	if out.MinCorrectRequired > 20 {
		out.MinCorrectRequired = 20
	}

	out.DisplayTitle = strings.TrimSpace(out.DisplayTitle)
	if out.DisplayTitle == "" {
		out.DisplayTitle = def.DisplayTitle
	}
	out.DisplayDesc = strings.TrimSpace(out.DisplayDesc)
	if out.DisplayDesc == "" {
		out.DisplayDesc = def.DisplayDesc
	}
	out.ShopCTAURL = strings.TrimSpace(out.ShopCTAURL)
	if out.ShopCTAURL == "" {
		out.ShopCTAURL = def.ShopCTAURL
	}
	return out
}

// RenderDisplayTitle 替换 {{threshold}} 占位符
func (r LabTeacherRewardRule) RenderDisplayTitle() string {
	return strings.ReplaceAll(r.DisplayTitle, "{{threshold}}", fmt.Sprintf("%d", r.Threshold))
}

// FormatLabCouponSummary 将券类型/面额/门槛格式化为老师一眼看懂的中文短句
func FormatLabCouponSummary(couponType string, value float64, minAmount float64) string {
	var mainPart string
	if strings.EqualFold(couponType, constants.CouponTypePercent) {
		mainPart = fmt.Sprintf("享立减 %.0f%% 优惠", value)
		if value != math.Trunc(value) {
			mainPart = fmt.Sprintf("享立减 %.1f%% 优惠", value)
		}
	} else {
		if value == math.Trunc(value) {
			mainPart = fmt.Sprintf("立减 ¥%.0f 课件抵扣券", value)
		} else {
			mainPart = fmt.Sprintf("立减 ¥%.2f 课件抵扣券", value)
		}
	}
	if minAmount > 0 {
		if minAmount == math.Trunc(minAmount) {
			return fmt.Sprintf("满 ¥%.0f %s", minAmount, mainPart)
		}
		return fmt.Sprintf("满 ¥%.2f %s", minAmount, mainPart)
	}
	return fmt.Sprintf("无门槛%s", mainPart)
}

// LoadLabFeatureFlagsFromSetting 读取全局功能开关（缺失时回退安全默认值）
func LoadLabFeatureFlagsFromSetting(settingService *SettingService) LabFeatureFlags {
	flags := DefaultLabFeatureFlags()
	if settingService == nil {
		return flags
	}
	raw, err := settingService.GetByKey(SettingKeyLabFeatureFlags)
	if err != nil || len(raw) == 0 {
		return flags
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return flags
	}
	_ = json.Unmarshal(data, &flags)
	return flags
}

// SaveLabFeatureFlagsToSetting 持久化全局功能开关
func SaveLabFeatureFlagsToSetting(settingService *SettingService, flags LabFeatureFlags) (LabFeatureFlags, error) {
	if settingService == nil {
		return flags, ErrLabEntitlementInvalid
	}
	payload := map[string]interface{}{
		"teacher_reward_coupon_enabled": flags.TeacherRewardCouponEnabled,
		"teacher_annual_pass_enabled":   flags.TeacherAnnualPassEnabled,
		"physical_kit_redeem_enabled":   flags.PhysicalKitRedeemEnabled,
		"school_license_enabled":        flags.SchoolLicenseEnabled,
	}
	if _, err := settingService.Update(SettingKeyLabFeatureFlags, payload); err != nil {
		return flags, err
	}
	return flags, nil
}

// LoadLabTeacherRewardRuleFromSetting 读取并标准化教师发券规则
func LoadLabTeacherRewardRuleFromSetting(settingService *SettingService) LabTeacherRewardRule {
	rule := DefaultLabTeacherRewardRule()
	if settingService == nil {
		return rule
	}
	raw, err := settingService.GetByKey(SettingKeyLabTeacherRewardRule)
	if err != nil || len(raw) == 0 {
		return rule
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return rule
	}
	_ = json.Unmarshal(data, &rule)
	return NormalizeLabTeacherRewardRule(rule)
}

// SaveLabTeacherRewardRuleToSetting 标准化并持久化教师发券规则
func SaveLabTeacherRewardRuleToSetting(settingService *SettingService, in LabTeacherRewardRule) (LabTeacherRewardRule, error) {
	normalized := NormalizeLabTeacherRewardRule(in)
	if settingService == nil {
		return normalized, ErrLabEntitlementInvalid
	}
	payload := map[string]interface{}{
		"enabled":              normalized.Enabled,
		"threshold":            normalized.Threshold,
		"coupon_type":          normalized.CouponType,
		"coupon_value":         normalized.CouponValue,
		"min_amount":           normalized.MinAmount,
		"max_discount":         normalized.MaxDiscount,
		"valid_days":           normalized.ValidDays,
		"scope_type":           normalized.ScopeType,
		"scope_ref_ids":        normalized.ScopeRefIDs,
		"daily_issue_limit":    normalized.DailyIssueLimit,
		"min_correct_required": normalized.MinCorrectRequired,
		"display_title":        normalized.DisplayTitle,
		"display_desc":         normalized.DisplayDesc,
		"shop_cta_url":         normalized.ShopCTAURL,
	}
	if _, err := settingService.Update(SettingKeyLabTeacherRewardRule, payload); err != nil {
		return normalized, err
	}
	return normalized, nil
}

// LabTeacherAnnualPassConfig 教师省心年卡预埋配置（受 teacher_annual_pass_enabled 总控开关约束，默认关闭暂缓上线）
type LabTeacherAnnualPassConfig struct {
	TermTTLDays      int    `json:"term_ttl_days"`       // 学期长效班级任务最大保留天数（30~365，默认 180 天）
	MaxTasksPerClass int    `json:"max_tasks_per_class"` // 预留单学期任务数说明（默认 60）
	SkuCode          string `json:"sku_code"`            // 可选关联商城年卡商品 SKU 编码
	ShopDiscountNote string `json:"shop_discount_note"`  // 年卡课件配套权益说明文案
}

// DefaultLabTeacherAnnualPassConfig 返回默认教师省心年卡预埋参数
func DefaultLabTeacherAnnualPassConfig() LabTeacherAnnualPassConfig {
	return LabTeacherAnnualPassConfig{
		TermTTLDays:      180,
		MaxTasksPerClass: 60,
		SkuCode:          "xiaobei_teacher_annual",
		ShopDiscountNote: "支持整学期 180 天班级任务留存与一键导出班级学情评价 CSV 报表。",
	}
}

// NormalizeLabTeacherAnnualPassConfig 清洗并校验教师省心年卡配置
func NormalizeLabTeacherAnnualPassConfig(in LabTeacherAnnualPassConfig) LabTeacherAnnualPassConfig {
	def := DefaultLabTeacherAnnualPassConfig()
	out := in
	if out.TermTTLDays < 30 {
		out.TermTTLDays = def.TermTTLDays
	}
	if out.TermTTLDays > 365 {
		out.TermTTLDays = 365
	}
	if out.MaxTasksPerClass < 1 {
		out.MaxTasksPerClass = def.MaxTasksPerClass
	}
	if out.MaxTasksPerClass > 500 {
		out.MaxTasksPerClass = 500
	}
	out.SkuCode = strings.TrimSpace(out.SkuCode)
	out.ShopDiscountNote = strings.TrimSpace(out.ShopDiscountNote)
	if out.ShopDiscountNote == "" {
		out.ShopDiscountNote = def.ShopDiscountNote
	}
	return out
}

// LoadLabTeacherAnnualPassConfigFromSetting 读取教师省心年卡配置
func LoadLabTeacherAnnualPassConfigFromSetting(settingService *SettingService) LabTeacherAnnualPassConfig {
	cfg := DefaultLabTeacherAnnualPassConfig()
	if settingService == nil {
		return cfg
	}
	raw, err := settingService.GetByKey(SettingKeyLabTeacherAnnualPassConfig)
	if err != nil || len(raw) == 0 {
		return cfg
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return cfg
	}
	_ = json.Unmarshal(data, &cfg)
	return NormalizeLabTeacherAnnualPassConfig(cfg)
}

// SaveLabTeacherAnnualPassConfigToSetting 持久化教师省心年卡配置
func SaveLabTeacherAnnualPassConfigToSetting(settingService *SettingService, in LabTeacherAnnualPassConfig) (LabTeacherAnnualPassConfig, error) {
	normalized := NormalizeLabTeacherAnnualPassConfig(in)
	if settingService == nil {
		return normalized, ErrLabEntitlementInvalid
	}
	payload := map[string]interface{}{
		"term_ttl_days":       normalized.TermTTLDays,
		"max_tasks_per_class": normalized.MaxTasksPerClass,
		"sku_code":            normalized.SkuCode,
		"shop_discount_note":  normalized.ShopDiscountNote,
	}
	if _, err := settingService.Update(SettingKeyLabTeacherAnnualPassConfig, payload); err != nil {
		return normalized, err
	}
	return normalized, nil
}
