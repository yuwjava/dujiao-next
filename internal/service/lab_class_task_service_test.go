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

func setupLabClassTaskTestEnv(t *testing.T) (*LabClassTaskService, *time.Time) {
	t.Helper()
	dsn := fmt.Sprintf("file:lab_class_task_test_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	if err := db.AutoMigrate(&models.LabClassTask{}, &models.LabClassTaskSubmission{}); err != nil {
		t.Fatalf("auto migrate failed: %v", err)
	}

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	repo := repository.NewLabClassTaskRepository(db)
	svc := NewLabClassTaskService(repo)
	svc.now = func() time.Time { return now }
	return svc, &now
}

func TestLabClassTaskLifecycleAndHeatmap(t *testing.T) {
	svc, now := setupLabClassTaskTestEnv(t)

	// 1. 创建 72h 班级免费任务码
	created, err := svc.CreateTask(CreateLabClassTaskInput{
		LessonID:    "elastic-car",
		LessonTitle: "用弹力驱动小车",
		ClassLabel:  "五(3)班",
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	if len(created.TaskCode) != 6 {
		t.Fatalf("expected 6-char task code, got %q", created.TaskCode)
	}
	if created.TeacherKey == "" {
		t.Fatalf("expected non-empty teacher key")
	}

	// 2. 学生端校验有效
	pub, err := svc.GetPublicTask(created.TaskCode)
	if err != nil {
		t.Fatalf("GetPublicTask failed: %v", err)
	}
	if !pub.Active || pub.Expired || pub.LessonID != "elastic-car" || pub.ClassLabel != "五(3)班" {
		t.Fatalf("unexpected public task status: %+v", pub)
	}

	// 3. 学号越界校验
	if _, err := svc.SubmitTask(created.TaskCode, SubmitLabClassTaskInput{
		LessonID:       "elastic-car",
		SeatNo:         0,
		CorrectCount:   3,
		TotalQuestions: 4,
	}); !errors.Is(err, ErrLabClassTaskInvalid) {
		t.Fatalf("expected ErrLabClassTaskInvalid for seat_no=0, got %v", err)
	}
	if _, err := svc.SubmitTask(created.TaskCode, SubmitLabClassTaskInput{
		LessonID:       "elastic-car",
		SeatNo:         61,
		CorrectCount:   3,
		TotalQuestions: 4,
	}); !errors.Is(err, ErrLabClassTaskInvalid) {
		t.Fatalf("expected ErrLabClassTaskInvalid for seat_no=61, got %v", err)
	}

	// 4. 提交 15 号与 8 号学生成绩，且 15 号重复提交一次应覆盖更新并累加 attempt_count
	sub1, err := svc.SubmitTask(created.TaskCode, SubmitLabClassTaskInput{
		LessonID:       "elastic-car",
		SeatNo:         15,
		CorrectCount:   2,
		TotalQuestions: 4,
		Stars:          1,
		WrongQIDs:      []string{"ec-q2", "ec-q4"},
		Answered:       map[string]bool{"ec-q1": true, "ec-q2": false, "ec-q3": true, "ec-q4": false},
	})
	if err != nil || sub1.AttemptCount != 1 {
		t.Fatalf("first submit failed: %+v, err=%v", sub1, err)
	}
	sub1Retry, err := svc.SubmitTask(created.TaskCode, SubmitLabClassTaskInput{
		LessonID:       "elastic-car",
		SeatNo:         15,
		CorrectCount:   3,
		TotalQuestions: 4,
		Stars:          2,
		WrongQIDs:      []string{"ec-q4"},
		Answered:       map[string]bool{"ec-q1": true, "ec-q2": true, "ec-q3": true, "ec-q4": false},
	})
	if err != nil || sub1Retry.AttemptCount != 2 {
		t.Fatalf("retry submit expected attempt_count=2, got %+v, err=%v", sub1Retry, err)
	}
	if _, err := svc.SubmitTask(created.TaskCode, SubmitLabClassTaskInput{
		LessonID:       "elastic-car",
		SeatNo:         8,
		CorrectCount:   4,
		TotalQuestions: 4,
		Stars:          3,
		WrongQIDs:      []string{},
		Answered:       map[string]bool{"ec-q1": true, "ec-q2": true, "ec-q3": true, "ec-q4": true},
	}); err != nil {
		t.Fatalf("seat 8 submit failed: %v", err)
	}

	// 5. 错误 teacher_key 拒绝查看班级报告
	if _, err := svc.GetTaskReport(created.TaskCode, "wrong-key"); !errors.Is(err, ErrLabClassTaskUnauthorized) {
		t.Fatalf("expected ErrLabClassTaskUnauthorized, got %v", err)
	}

	// 6. 正确 teacher_key 拉取错题热力榜与学号墙
	report, err := svc.GetTaskReport(created.TaskCode, created.TeacherKey)
	if err != nil {
		t.Fatalf("GetTaskReport failed: %v", err)
	}
	if report.Summary.CompletedCount != 2 || report.Summary.FullScoreCount != 1 {
		t.Fatalf("unexpected report summary: %+v", report.Summary)
	}
	// (3+4) / (4+4) = 87.5%
	if report.Summary.AvgAccuracy != 87.5 {
		t.Fatalf("expected avg accuracy 87.5, got %v", report.Summary.AvgAccuracy)
	}
	if len(report.CompletedSeats) != 2 || report.CompletedSeats[0].SeatNo != 8 || report.CompletedSeats[1].SeatNo != 15 {
		t.Fatalf("expected seats ordered [8, 15], got %+v", report.CompletedSeats)
	}
	if len(report.QuestionStats) != 4 || report.QuestionStats[0].QuestionID != "ec-q4" || report.QuestionStats[0].ErrorRate != 50 {
		t.Fatalf("expected ec-q4 top error 50%%, got %+v", report.QuestionStats)
	}

	// 7. 管理端只读统计列表
	adminItems, total, err := svc.AdminListTasks(repository.LabClassTaskListFilter{
		Keyword: "五(3)",
		Status:  "active",
		Page:    1,
		PageSize: 20,
	})
	if err != nil || total != 1 || len(adminItems) != 1 {
		t.Fatalf("AdminListTasks failed: total=%d len=%d err=%v", total, len(adminItems), err)
	}
	if adminItems[0].CompletedCount != 2 || adminItems[0].TotalAttempts != 3 || adminItems[0].AvgAccuracy != 87.5 {
		t.Fatalf("unexpected admin stats: %+v", adminItems[0])
	}

	// 8. 超过 72 小时后自动过期并拒绝新提交
	*now = now.Add(73 * time.Hour)
	pubExpired, err := svc.GetPublicTask(created.TaskCode)
	if err != nil {
		t.Fatalf("GetPublicTask after expiry failed: %v", err)
	}
	if pubExpired.Active || !pubExpired.Expired {
		t.Fatalf("expected expired status after 73h, got %+v", pubExpired)
	}
	if _, err := svc.SubmitTask(created.TaskCode, SubmitLabClassTaskInput{
		LessonID:       "elastic-car",
		SeatNo:         20,
		CorrectCount:   4,
		TotalQuestions: 4,
	}); !errors.Is(err, ErrLabClassTaskExpired) {
		t.Fatalf("expected ErrLabClassTaskExpired after 73h, got %v", err)
	}
}

func TestLabClassTaskConfigurableTeacherRewardCoupon(t *testing.T) {
	dsn := fmt.Sprintf("file:lab_class_task_reward_test_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	if err := db.AutoMigrate(
		&models.LabClassTask{},
		&models.LabClassTaskSubmission{},
		&models.Setting{},
		&models.Coupon{},
		&models.CouponUsage{},
	); err != nil {
		t.Fatalf("auto migrate failed: %v", err)
	}

	now := time.Now().UTC()
	taskRepo := repository.NewLabClassTaskRepository(db)
	settingRepo := repository.NewSettingRepository(db)
	settingSvc := NewSettingService(settingRepo)
	couponRepo := repository.NewCouponRepository(db)
	couponUsageRepo := repository.NewCouponUsageRepository(db)
	couponSvc := NewCouponService(couponRepo, couponUsageRepo)

	svc := NewLabClassTaskService(taskRepo)
	svc.SetRewardDeps(settingSvc, couponRepo)
	svc.now = func() time.Time { return now }

	// 1. 默认 Feature Flags：奖励券开启，年卡/实物盒/校级授权均默认关闭
	flags := LoadLabFeatureFlagsFromSetting(settingSvc)
	if !flags.TeacherRewardCouponEnabled || flags.TeacherAnnualPassEnabled || flags.PhysicalKitRedeemEnabled || flags.SchoolLicenseEnabled {
		t.Fatalf("unexpected default feature flags: %+v", flags)
	}

	// 2. 自定义后台规则：满 3 位有效学号（至少答对 2 题）赠送满 19 减 6 元全场券，有效期 14 天
	savedRule, err := SaveLabTeacherRewardRuleToSetting(settingSvc, LabTeacherRewardRule{
		Enabled:            true,
		Threshold:          3,
		CouponType:         constants.CouponTypeFixed,
		CouponValue:        6.0,
		MinAmount:          19.0,
		ValidDays:          14,
		ScopeType:          constants.ScopeTypeAll,
		DailyIssueLimit:    1,
		MinCorrectRequired: 2,
		DisplayTitle:       "本班满 {{threshold}} 人有效通关即赠课件券",
		DisplayDesc:        "自定义激励说明",
		ShopCTAURL:         "https://shop.beikevip.site/courses",
	})
	if err != nil {
		t.Fatalf("SaveLabTeacherRewardRuleToSetting failed: %v", err)
	}
	if savedRule.RenderDisplayTitle() != "本班满 3 人有效通关即赠课件券" {
		t.Fatalf("unexpected rendered title: %q", savedRule.RenderDisplayTitle())
	}

	// 3. 创建任务并提交：1 号仅答对 1 题（不计入有效数），2/3 号达标但尚未满 3 人
	created, err := svc.CreateTask(CreateLabClassTaskInput{
		LessonID:    "gravity-car",
		LessonTitle: "用重力驱动小车",
		ClassLabel:  "五(1)班",
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	for _, tc := range []struct {
		seat, correct int
	}{
		{1, 1}, // 无效（< min_correct_required=2）
		{2, 3},
		{3, 4},
	} {
		if _, err := svc.SubmitTask(created.TaskCode, SubmitLabClassTaskInput{
			LessonID:       "gravity-car",
			SeatNo:         tc.seat,
			CorrectCount:   tc.correct,
			TotalQuestions: 4,
			Stars:          2,
		}); err != nil {
			t.Fatalf("SubmitTask seat %d failed: %v", tc.seat, err)
		}
	}

	repBefore, err := svc.GetTaskReport(created.TaskCode, created.TeacherKey)
	if err != nil {
		t.Fatalf("GetTaskReport failed: %v", err)
	}
	if repBefore.RewardProgress == nil || repBefore.RewardProgress.Unlocked || repBefore.RewardProgress.ValidCount != 2 || repBefore.RewardProgress.Remaining != 1 {
		t.Fatalf("expected 2/3 not unlocked yet, got %+v", repBefore.RewardProgress)
	}

	// 4. 第 4 号提交（答对 2 题）-> 有效数达到 3 -> 自动签发一次性商城全场优惠券 BKTCH-...
	if _, err := svc.SubmitTask(created.TaskCode, SubmitLabClassTaskInput{
		LessonID:       "gravity-car",
		SeatNo:         4,
		CorrectCount:   2,
		TotalQuestions: 4,
		Stars:          2,
	}); err != nil {
		t.Fatalf("SubmitTask seat 4 failed: %v", err)
	}
	// 第 5 号继续提交不应重复发券
	if _, err := svc.SubmitTask(created.TaskCode, SubmitLabClassTaskInput{
		LessonID:       "gravity-car",
		SeatNo:         5,
		CorrectCount:   4,
		TotalQuestions: 4,
		Stars:          3,
	}); err != nil {
		t.Fatalf("SubmitTask seat 5 failed: %v", err)
	}

	repAfter, err := svc.GetTaskReport(created.TaskCode, created.TeacherKey)
	if err != nil {
		t.Fatalf("GetTaskReport after unlock failed: %v", err)
	}
	if repAfter.RewardProgress == nil || !repAfter.RewardProgress.Unlocked || repAfter.RewardProgress.CouponCode == "" {
		t.Fatalf("expected unlocked coupon, got %+v", repAfter.RewardProgress)
	}
	code := repAfter.RewardProgress.CouponCode

	// 5. 验证签发的优惠券真实存在于商城 Coupon 表，且 ScopeType="all" 可直接通过 CouponService 核销计算折扣
	coupon, err := couponRepo.GetByCode(code)
	if err != nil || coupon == nil {
		t.Fatalf("expected coupon %q in db, err=%v", code, err)
	}
	if coupon.ScopeType != constants.ScopeTypeAll || coupon.UsageLimit != 1 {
		t.Fatalf("unexpected coupon attributes: %+v", coupon)
	}
	discount, _, err := couponSvc.ApplyCoupon(
		models.NewMoneyFromDecimal(decimal.NewFromInt(29)),
		code,
		0,
		[]models.OrderItem{
			{ProductID: 999, TotalPrice: models.NewMoneyFromDecimal(decimal.NewFromInt(29))},
		},
		true,
		0,
	)
	if err != nil {
		t.Fatalf("CouponService.ApplyCoupon for ScopeTypeAll failed: %v", err)
	}
	if !discount.Decimal.Equal(decimal.NewFromInt(6)) {
		t.Fatalf("expected discount 6, got %s", discount.Decimal.String())
	}

	// 6. 验证每日上限（daily_issue_limit=1）：第二个班满 3 人不再发券，并在报告中标记 DailyCapHit
	created2, err := svc.CreateTask(CreateLabClassTaskInput{
		LessonID:    "gravity-car",
		LessonTitle: "用重力驱动小车",
		ClassLabel:  "五(2)班",
	})
	if err != nil {
		t.Fatalf("CreateTask 2 failed: %v", err)
	}
	for _, seat := range []int{1, 2, 3} {
		if _, err := svc.SubmitTask(created2.TaskCode, SubmitLabClassTaskInput{
			LessonID:       "gravity-car",
			SeatNo:         seat,
			CorrectCount:   3,
			TotalQuestions: 4,
			Stars:          2,
		}); err != nil {
			t.Fatalf("SubmitTask task2 seat %d failed: %v", seat, err)
		}
	}
	rep2, err := svc.GetTaskReport(created2.TaskCode, created2.TeacherKey)
	if err != nil {
		t.Fatalf("GetTaskReport task2 failed: %v", err)
	}
	if rep2.RewardProgress == nil || rep2.RewardProgress.Unlocked || !rep2.RewardProgress.DailyCapHit {
		t.Fatalf("expected daily cap hit without issuing coupon, got %+v", rep2.RewardProgress)
	}

	// 7. 关闭全局功能开关：未发过券的任务自动隐藏 RewardProgress，已发过券的历史任务仍能看到自己的券码
	if _, err := SaveLabFeatureFlagsToSetting(settingSvc, LabFeatureFlags{
		TeacherRewardCouponEnabled: false,
	}); err != nil {
		t.Fatalf("SaveLabFeatureFlagsToSetting failed: %v", err)
	}
	rep2Hidden, _ := svc.GetTaskReport(created2.TaskCode, created2.TeacherKey)
	if rep2Hidden.RewardProgress != nil {
		t.Fatalf("expected hidden reward_progress when feature flag disabled, got %+v", rep2Hidden.RewardProgress)
	}
	rep1Kept, _ := svc.GetTaskReport(created.TaskCode, created.TeacherKey)
	if rep1Kept.RewardProgress == nil || rep1Kept.RewardProgress.CouponCode != code {
		t.Fatalf("expected already-issued coupon preserved when flag turned off, got %+v", rep1Kept.RewardProgress)
	}
}

func TestLabTeacherAnnualPassGatedByFeatureFlag(t *testing.T) {
	dsn := fmt.Sprintf("file:lab_annual_pass_test_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	if err := db.AutoMigrate(&models.LabClassTask{}, &models.LabClassTaskSubmission{}, &models.Setting{}); err != nil {
		t.Fatalf("auto migrate failed: %v", err)
	}

	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	taskRepo := repository.NewLabClassTaskRepository(db)
	settingSvc := NewSettingService(repository.NewSettingRepository(db))
	svc := NewLabClassTaskService(taskRepo)
	svc.SetRewardDeps(settingSvc, nil)
	svc.now = func() time.Time { return now }

	// 1. 默认关闭（teacher_annual_pass_enabled=false）：超长 TTL 被压回 168h，且 CSV 导出返回 ErrLabFeatureDisabled
	createdClosed, err := svc.CreateTask(CreateLabClassTaskInput{
		LessonID:    "light-bulb",
		LessonTitle: "点亮小灯泡",
		ClassLabel:  "=四(1)班",
		TTLHours:    4320,
	})
	if err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}
	expClosed, _ := time.Parse(time.RFC3339, createdClosed.ExpiresAt)
	if expClosed.Sub(now) != 168*time.Hour {
		t.Fatalf("expected TTL capped at 168h when annual pass disabled, got %v", expClosed.Sub(now))
	}
	if _, _, err := svc.ExportTaskReportCSV(createdClosed.TaskCode, createdClosed.TeacherKey); !errors.Is(err, ErrLabFeatureDisabled) {
		t.Fatalf("expected ErrLabFeatureDisabled when annual pass disabled, got %v", err)
	}
	repClosed, err := svc.GetTaskReport(createdClosed.TaskCode, createdClosed.TeacherKey)
	if err != nil || repClosed.TeacherAnnualPassEnabled {
		t.Fatalf("expected teacher_annual_pass_enabled=false in report, got err=%v flag=%v", err, repClosed.TeacherAnnualPassEnabled)
	}

	// 2. 后台显式开启 teacher_annual_pass_enabled=true 后：允许 180 天学期任务 + 导出带 BOM 与防公式注入的 CSV
	if _, err := SaveLabFeatureFlagsToSetting(settingSvc, LabFeatureFlags{
		TeacherRewardCouponEnabled: true,
		TeacherAnnualPassEnabled:   true,
	}); err != nil {
		t.Fatalf("SaveLabFeatureFlagsToSetting failed: %v", err)
	}
	if _, err := SaveLabTeacherAnnualPassConfigToSetting(settingSvc, LabTeacherAnnualPassConfig{
		TermTTLDays:      180,
		MaxTasksPerClass: 80,
		SkuCode:          "xiaobei_teacher_annual",
		ShopDiscountNote: "整学期任务与报表",
	}); err != nil {
		t.Fatalf("SaveLabTeacherAnnualPassConfigToSetting failed: %v", err)
	}

	createdOpen, err := svc.CreateTask(CreateLabClassTaskInput{
		LessonID:    "light-bulb",
		LessonTitle: "点亮小灯泡",
		ClassLabel:  "=四(1)班",
		TTLHours:    4320,
	})
	if err != nil {
		t.Fatalf("CreateTask open failed: %v", err)
	}
	expOpen, _ := time.Parse(time.RFC3339, createdOpen.ExpiresAt)
	if expOpen.Sub(now) != 180*24*time.Hour {
		t.Fatalf("expected 180-day TTL when annual pass enabled, got %v", expOpen.Sub(now))
	}
	if _, err := svc.SubmitTask(createdOpen.TaskCode, SubmitLabClassTaskInput{
		LessonID:       "light-bulb",
		SeatNo:         8,
		CorrectCount:   3,
		TotalQuestions: 4,
		Stars:          2,
		WrongQIDs:      []string{"q4"},
	}); err != nil {
		t.Fatalf("SubmitTask failed: %v", err)
	}
	csvBytes, filename, err := svc.ExportTaskReportCSV(createdOpen.TaskCode, createdOpen.TeacherKey)
	if err != nil {
		t.Fatalf("ExportTaskReportCSV failed: %v", err)
	}
	if !strings.HasSuffix(filename, ".csv") {
		t.Fatalf("unexpected filename: %q", filename)
	}
	if len(csvBytes) < 3 || csvBytes[0] != 0xEF || csvBytes[1] != 0xBB || csvBytes[2] != 0xBF {
		t.Fatalf("expected UTF-8 BOM prefix")
	}
	csvText := string(csvBytes[3:])
	if !strings.Contains(csvText, "'=四(1)班") || !strings.Contains(csvText, "75.0%") || !strings.Contains(csvText, "q4") {
		t.Fatalf("unexpected csv content:\n%s", csvText)
	}
}
