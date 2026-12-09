package service

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/repository"

	"github.com/shopspring/decimal"
)

const (
	LabClassTaskDefaultTTLHours = 72
	LabClassTaskMinTTLHours     = 24
	LabClassTaskMaxTTLHours     = 168
	LabClassTaskMinSeatNo       = 1
	LabClassTaskMaxSeatNo       = 60
)

var (
	ErrLabClassTaskInvalid      = errors.New("lab class task invalid")
	ErrLabClassTaskNotFound     = errors.New("lab class task not found")
	ErrLabClassTaskExpired      = errors.New("lab class task expired")
	ErrLabClassTaskUnauthorized = errors.New("lab class task unauthorized")
	ErrLabFeatureDisabled       = errors.New("lab feature disabled")

	labLessonSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

// LabClassTaskService 小备实验室 72h 班级免费任务码与匿名学号错题统计服务
type LabClassTaskService struct {
	repo           repository.LabClassTaskRepository
	settingService *SettingService
	couponRepo     repository.CouponRepository
	now            func() time.Time
}

// NewLabClassTaskService 创建服务实例
func NewLabClassTaskService(repo repository.LabClassTaskRepository) *LabClassTaskService {
	return &LabClassTaskService{
		repo: repo,
		now:  func() time.Time { return time.Now().UTC() },
	}
}

// SetRewardDeps 注入教师奖励优惠券依赖（设置服务与商城优惠券仓储）
func (s *LabClassTaskService) SetRewardDeps(settingService *SettingService, couponRepo repository.CouponRepository) {
	if s == nil {
		return
	}
	s.settingService = settingService
	s.couponRepo = couponRepo
}

// CreateLabClassTaskInput 创建 72h 班级任务请求
type CreateLabClassTaskInput struct {
	LessonID      string `json:"lesson_id"`
	LessonTitle   string `json:"lesson_title"`
	ClassLabel    string `json:"class_label"`
	TTLHours      int    `json:"ttl_hours"`
	TeacherUserID *uint  `json:"teacher_user_id,omitempty"`
}

// CreateLabClassTaskResp 创建结果（teacher_key 明文仅返回本次）
type CreateLabClassTaskResp struct {
	TaskCode    string `json:"task_code"`
	TeacherKey  string `json:"teacher_key"`
	LessonID    string `json:"lesson_id"`
	LessonTitle string `json:"lesson_title"`
	ClassLabel  string `json:"class_label"`
	ExpiresAt   string `json:"expires_at"`
	ShareURL    string `json:"share_url"`
	ReportURL   string `json:"report_url"`
}

// LabClassTaskPublicStatus 学生端查询班级任务码状态
type LabClassTaskPublicStatus struct {
	Active         bool   `json:"active"`
	Expired        bool   `json:"expired"`
	TaskCode       string `json:"task_code"`
	LessonID       string `json:"lesson_id"`
	LessonTitle    string `json:"lesson_title"`
	ClassLabel     string `json:"class_label"`
	ExpiresAt      string `json:"expires_at"`
	CompletedCount int64  `json:"completed_count"`
}

// SubmitLabClassTaskInput 学生匿名学号提交
type SubmitLabClassTaskInput struct {
	LessonID       string          `json:"lesson_id"`
	SeatNo         int             `json:"seat_no"`
	CorrectCount   int             `json:"correct_count"`
	TotalQuestions int             `json:"total_questions"`
	Stars          int             `json:"stars"`
	WrongQIDs      []string        `json:"wrong_q_ids"`
	Answered       map[string]bool `json:"answered"`
}

// SubmitLabClassTaskResp 提交响应
type SubmitLabClassTaskResp struct {
	Recorded     bool   `json:"recorded"`
	TaskCode     string `json:"task_code"`
	SeatNo       int    `json:"seat_no"`
	AttemptCount int    `json:"attempt_count"`
	SubmittedAt  string `json:"submitted_at"`
}

// LabClassTaskSeatItem 班级报告中单个学号成绩
type LabClassTaskSeatItem struct {
	SeatNo         int      `json:"seat_no"`
	CorrectCount   int      `json:"correct_count"`
	TotalQuestions int      `json:"total_questions"`
	Stars          int      `json:"stars"`
	WrongQIDs      []string `json:"wrong_q_ids"`
	AttemptCount   int      `json:"attempt_count"`
	SubmittedAt    string   `json:"submitted_at"`
}

// LabClassTaskQuestionStat 班级单题错误率热力统计
type LabClassTaskQuestionStat struct {
	QuestionID   string  `json:"question_id"`
	AttemptCount int     `json:"attempt_count"`
	WrongCount   int     `json:"wrong_count"`
	ErrorRate    float64 `json:"error_rate"` // 0..100 百分比
	WrongSeats   []int   `json:"wrong_seats"`
}

// LabClassTaskReportSummary 班级整体汇总
type LabClassTaskReportSummary struct {
	CompletedCount int     `json:"completed_count"`
	AvgAccuracy    float64 `json:"avg_accuracy"` // 0..100 百分比
	FullScoreCount int     `json:"full_score_count"`
}

// LabClassTaskRewardProgress 教师奖励发券进度与解锁结果（由后台配置动态驱动）
type LabClassTaskRewardProgress struct {
	Enabled       bool   `json:"enabled"`
	Threshold     int    `json:"threshold"`
	ValidCount    int    `json:"valid_count"`
	Remaining     int    `json:"remaining"`
	Unlocked      bool   `json:"unlocked"`
	DisplayTitle  string `json:"display_title"`
	DisplayDesc   string `json:"display_desc"`
	CouponSummary string `json:"coupon_summary"`
	CouponCode    string `json:"coupon_code,omitempty"`
	IssuedAt      string `json:"issued_at,omitempty"`
	ExpiresAt     string `json:"expires_at,omitempty"`
	ShopCTAURL    string `json:"shop_cta_url"`
	DailyCapHit   bool   `json:"daily_cap_hit,omitempty"`
}

// LabClassTaskReportResp 教师端班级错题热力榜响应
type LabClassTaskReportResp struct {
	Task                     LabClassTaskPublicStatus    `json:"task"`
	Summary                  LabClassTaskReportSummary   `json:"summary"`
	CompletedSeats           []LabClassTaskSeatItem      `json:"completed_seats"`
	QuestionStats            []LabClassTaskQuestionStat  `json:"question_stats"`
	RewardProgress           *LabClassTaskRewardProgress `json:"reward_progress,omitempty"`
	TeacherAnnualPassEnabled bool                        `json:"teacher_annual_pass_enabled"`
}

// AdminLabClassTaskItem 后台只读统计行
type AdminLabClassTaskItem struct {
	ID               uint    `json:"id"`
	TaskCode         string  `json:"task_code"`
	LessonID         string  `json:"lesson_id"`
	LessonTitle      string  `json:"lesson_title"`
	ClassLabel       string  `json:"class_label"`
	Status           string  `json:"status"`          // active | expired | closed
	CompletedCount   int     `json:"completed_count"` // 已提交学号数
	TotalAttempts    int     `json:"total_attempts"`  // 累计提交人次
	AvgAccuracy      float64 `json:"avg_accuracy"`    // 0..100
	FullScoreCount   int     `json:"full_score_count"`
	RewardCouponCode string  `json:"reward_coupon_code,omitempty"`
	RewardIssuedAt   string  `json:"reward_issued_at,omitempty"`
	ExpiresAt        string  `json:"expires_at"`
	CreatedAt        string  `json:"created_at"`
}

// CreateTask 生成 72h 班级免费任务码
func (s *LabClassTaskService) CreateTask(in CreateLabClassTaskInput) (*CreateLabClassTaskResp, error) {
	if s.repo == nil {
		return nil, ErrLabClassTaskInvalid
	}
	lessonID := strings.ToLower(strings.TrimSpace(in.LessonID))
	if !labLessonSlugRe.MatchString(lessonID) {
		return nil, ErrLabClassTaskInvalid
	}
	lessonTitle := labClassTaskTruncateRunes(strings.TrimSpace(in.LessonTitle), 80)
	classLabel := labClassTaskTruncateRunes(strings.TrimSpace(in.ClassLabel), 32)

	maxTTLHours := LabClassTaskMaxTTLHours
	if flags := LoadLabFeatureFlagsFromSetting(s.settingService); flags.TeacherAnnualPassEnabled {
		annualCfg := LoadLabTeacherAnnualPassConfigFromSetting(s.settingService)
		if termHours := annualCfg.TermTTLDays * 24; termHours > maxTTLHours {
			maxTTLHours = termHours
		}
	}
	ttlHours := in.TTLHours
	if ttlHours <= 0 {
		ttlHours = LabClassTaskDefaultTTLHours
	}
	if ttlHours < LabClassTaskMinTTLHours {
		ttlHours = LabClassTaskMinTTLHours
	}
	if ttlHours > maxTTLHours {
		ttlHours = maxTTLHours
	}

	teacherKey, err := labClassTaskRandomHex(16)
	if err != nil {
		return nil, err
	}
	keyHash := labClassTaskSHA256Hex(teacherKey)

	var taskCode string
	for i := 0; i < 6; i++ {
		cand, genErr := generateTaskCode(6)
		if genErr != nil {
			return nil, genErr
		}
		existing, findErr := s.repo.FindTaskByCode(cand)
		if findErr != nil {
			return nil, findErr
		}
		if existing == nil {
			taskCode = cand
			break
		}
	}
	if taskCode == "" {
		return nil, errors.New("failed to allocate unique task code")
	}

	now := s.now().UTC()
	expiresAt := now.Add(time.Duration(ttlHours) * time.Hour)
	task := &models.LabClassTask{
		TaskCode:       taskCode,
		TeacherKeyHash: keyHash,
		LessonID:       lessonID,
		LessonTitle:    lessonTitle,
		ClassLabel:     classLabel,
		TeacherUserID:  in.TeacherUserID,
		ExpiresAt:      expiresAt,
		Status:         models.LabClassTaskStatusActive,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.repo.CreateTask(task); err != nil {
		return nil, err
	}

	return &CreateLabClassTaskResp{
		TaskCode:    task.TaskCode,
		TeacherKey:  teacherKey,
		LessonID:    task.LessonID,
		LessonTitle: task.LessonTitle,
		ClassLabel:  task.ClassLabel,
		ExpiresAt:   task.ExpiresAt.UTC().Format(time.RFC3339),
		ShareURL:    fmt.Sprintf("%slesson/%s?task=%s", LabPlayBaseURL, task.LessonID, task.TaskCode),
		ReportURL:   fmt.Sprintf("%steacher-report?task=%s&key=%s", LabPlayBaseURL, task.TaskCode, teacherKey),
	}, nil
}

// GetPublicTask 查询任务是否处于 72h 免费有效期内
func (s *LabClassTaskService) GetPublicTask(code string) (*LabClassTaskPublicStatus, error) {
	if s.repo == nil {
		return nil, ErrLabClassTaskInvalid
	}
	task, err := s.repo.FindTaskByCode(code)
	if err != nil {
		return nil, err
	}
	if task == nil {
		return nil, ErrLabClassTaskNotFound
	}
	completedCount, err := s.repo.CountSubmissionsByTaskID(task.ID)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	expired := !task.ExpiresAt.After(now)
	active := task.Status == models.LabClassTaskStatusActive && !expired
	return &LabClassTaskPublicStatus{
		Active:         active,
		Expired:        expired,
		TaskCode:       task.TaskCode,
		LessonID:       task.LessonID,
		LessonTitle:    task.LessonTitle,
		ClassLabel:     task.ClassLabel,
		ExpiresAt:      task.ExpiresAt.UTC().Format(time.RFC3339),
		CompletedCount: completedCount,
	}, nil
}

// SubmitTask 学生匿名学号（1~60）提交完成情况
func (s *LabClassTaskService) SubmitTask(code string, in SubmitLabClassTaskInput) (*SubmitLabClassTaskResp, error) {
	if s.repo == nil {
		return nil, ErrLabClassTaskInvalid
	}
	if in.SeatNo < LabClassTaskMinSeatNo || in.SeatNo > LabClassTaskMaxSeatNo {
		return nil, ErrLabClassTaskInvalid
	}
	if in.TotalQuestions <= 0 || in.TotalQuestions > 20 {
		return nil, ErrLabClassTaskInvalid
	}
	if in.CorrectCount < 0 || in.CorrectCount > in.TotalQuestions {
		return nil, ErrLabClassTaskInvalid
	}

	task, err := s.repo.FindTaskByCode(code)
	if err != nil {
		return nil, err
	}
	if task == nil {
		return nil, ErrLabClassTaskNotFound
	}
	now := s.now().UTC()
	if task.Status != models.LabClassTaskStatusActive || !task.ExpiresAt.After(now) {
		return nil, ErrLabClassTaskExpired
	}
	if reqLesson := strings.ToLower(strings.TrimSpace(in.LessonID)); reqLesson != "" && reqLesson != task.LessonID {
		return nil, ErrLabClassTaskInvalid
	}

	stars := in.Stars
	if stars < 1 {
		stars = 1
	}
	if stars > 3 {
		stars = 3
	}

	wrongSeen := make(map[string]struct{}, len(in.WrongQIDs))
	wrongList := make([]string, 0, len(in.WrongQIDs))
	for _, qid := range in.WrongQIDs {
		cleaned := labClassTaskTruncateRunes(strings.TrimSpace(qid), 32)
		if cleaned == "" {
			continue
		}
		if _, exists := wrongSeen[cleaned]; exists {
			continue
		}
		wrongSeen[cleaned] = struct{}{}
		wrongList = append(wrongList, cleaned)
		if len(wrongList) >= 20 {
			break
		}
	}

	answeredMap := make(models.JSON, len(in.Answered))
	for qid, ok := range in.Answered {
		cleaned := labClassTaskTruncateRunes(strings.TrimSpace(qid), 32)
		if cleaned == "" {
			continue
		}
		answeredMap[cleaned] = ok
		if len(answeredMap) >= 20 {
			break
		}
	}

	sub := &models.LabClassTaskSubmission{
		TaskID:         task.ID,
		SeatNo:         in.SeatNo,
		CorrectCount:   in.CorrectCount,
		TotalQuestions: in.TotalQuestions,
		Stars:          stars,
		WrongQIDsJSON:  models.JSON{"ids": wrongList},
		AnsweredJSON:   answeredMap,
		AttemptCount:   1,
		SubmittedAt:    now,
		UpdatedAt:      now,
	}
	if err := s.repo.UpsertSubmission(sub); err != nil {
		return nil, err
	}

	// 检查是否触发教师达标自动发券（异步非阻断：发券异常不影响学生提交成功）
	s.tryIssueTeacherReward(task, now)

	return &SubmitLabClassTaskResp{
		Recorded:     true,
		TaskCode:     task.TaskCode,
		SeatNo:       sub.SeatNo,
		AttemptCount: sub.AttemptCount,
		SubmittedAt:  sub.SubmittedAt.UTC().Format(time.RFC3339),
	}, nil
}

// GetTaskReport 教师凭 teacher_key 拉取本班完成与错题热力榜
func (s *LabClassTaskService) GetTaskReport(code string, teacherKey string) (*LabClassTaskReportResp, error) {
	if s.repo == nil {
		return nil, ErrLabClassTaskInvalid
	}
	task, err := s.repo.FindTaskByCode(code)
	if err != nil {
		return nil, err
	}
	if task == nil {
		return nil, ErrLabClassTaskNotFound
	}
	keyTrimmed := strings.TrimSpace(teacherKey)
	if keyTrimmed == "" {
		return nil, ErrLabClassTaskUnauthorized
	}
	providedHash := labClassTaskSHA256Hex(keyTrimmed)
	if subtle.ConstantTimeCompare([]byte(providedHash), []byte(task.TeacherKeyHash)) != 1 {
		return nil, ErrLabClassTaskUnauthorized
	}

	subs, err := s.repo.ListSubmissionsByTaskID(task.ID)
	if err != nil {
		return nil, err
	}

	now := s.now().UTC()
	expired := !task.ExpiresAt.After(now)
	active := task.Status == models.LabClassTaskStatusActive && !expired

	summary, seatItems, qStats := aggregateClassTaskSubmissions(subs)
	rewardProgress := s.buildRewardProgress(task, subs)
	flags := LoadLabFeatureFlagsFromSetting(s.settingService)

	return &LabClassTaskReportResp{
		Task: LabClassTaskPublicStatus{
			Active:         active,
			Expired:        expired,
			TaskCode:       task.TaskCode,
			LessonID:       task.LessonID,
			LessonTitle:    task.LessonTitle,
			ClassLabel:     task.ClassLabel,
			ExpiresAt:      task.ExpiresAt.UTC().Format(time.RFC3339),
			CompletedCount: int64(len(subs)),
		},
		Summary:                  summary,
		CompletedSeats:           seatItems,
		QuestionStats:            qStats,
		RewardProgress:           rewardProgress,
		TeacherAnnualPassEnabled: flags.TeacherAnnualPassEnabled,
	}, nil
}

// ExportTaskReportCSV 教师省心年卡能力：导出本班匿名学号学情评价 CSV（受 teacher_annual_pass_enabled 总控开关拦截）
func (s *LabClassTaskService) ExportTaskReportCSV(code string, teacherKey string) ([]byte, string, error) {
	if s == nil || s.repo == nil {
		return nil, "", ErrLabClassTaskInvalid
	}
	flags := LoadLabFeatureFlagsFromSetting(s.settingService)
	if !flags.TeacherAnnualPassEnabled {
		return nil, "", ErrLabFeatureDisabled
	}
	report, err := s.GetTaskReport(code, teacherKey)
	if err != nil {
		return nil, "", err
	}

	var buf bytes.Buffer
	// 写入 UTF-8 BOM，避免 Excel 中文乱码
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"班级", "课程", "任务码", "学号", "答对题数", "总题数", "正确率", "星级", "提交次数", "错题编号", "最近提交时间"})
	for _, seat := range report.CompletedSeats {
		acc := "0.0%"
		if seat.TotalQuestions > 0 {
			acc = fmt.Sprintf("%.1f%%", float64(seat.CorrectCount)*100.0/float64(seat.TotalQuestions))
		}
		_ = w.Write([]string{
			sanitizeLabCSVCell(report.Task.ClassLabel),
			sanitizeLabCSVCell(report.Task.LessonTitle),
			sanitizeLabCSVCell(report.Task.TaskCode),
			strconv.Itoa(seat.SeatNo),
			strconv.Itoa(seat.CorrectCount),
			strconv.Itoa(seat.TotalQuestions),
			acc,
			strconv.Itoa(seat.Stars),
			strconv.Itoa(seat.AttemptCount),
			sanitizeLabCSVCell(strings.Join(seat.WrongQIDs, " / ")),
			seat.SubmittedAt,
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, "", err
	}
	filename := fmt.Sprintf("beikexiang-class-report-%s.csv", report.Task.TaskCode)
	return buf.Bytes(), filename, nil
}

func sanitizeLabCSVCell(v string) string {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return ""
	}
	switch trimmed[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + trimmed
	default:
		return trimmed
	}
}

// AdminListTasks 管理端只读分页查询班级任务码统计表
func (s *LabClassTaskService) AdminListTasks(filter repository.LabClassTaskListFilter) ([]AdminLabClassTaskItem, int64, error) {
	if s.repo == nil {
		return []AdminLabClassTaskItem{}, 0, nil
	}
	now := s.now().UTC()
	tasks, total, err := s.repo.ListTasksAdmin(filter, now)
	if err != nil {
		return nil, 0, err
	}
	if len(tasks) == 0 {
		return []AdminLabClassTaskItem{}, total, nil
	}

	ids := make([]uint, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	subs, err := s.repo.ListSubmissionsByTaskIDs(ids)
	if err != nil {
		return nil, 0, err
	}
	subsByTask := make(map[uint][]models.LabClassTaskSubmission, len(tasks))
	for _, sub := range subs {
		subsByTask[sub.TaskID] = append(subsByTask[sub.TaskID], sub)
	}

	items := make([]AdminLabClassTaskItem, 0, len(tasks))
	for _, t := range tasks {
		tSubs := subsByTask[t.ID]
		summary, _, _ := aggregateClassTaskSubmissions(tSubs)
		totalAttempts := 0
		for _, sub := range tSubs {
			if sub.AttemptCount > 0 {
				totalAttempts += sub.AttemptCount
			} else {
				totalAttempts++
			}
		}
		effectiveStatus := t.Status
		if effectiveStatus == models.LabClassTaskStatusActive && !t.ExpiresAt.After(now) {
			effectiveStatus = "expired"
		}
		rewardIssuedAt := ""
		if t.RewardIssuedAt != nil {
			rewardIssuedAt = t.RewardIssuedAt.UTC().Format(time.RFC3339)
		}
		items = append(items, AdminLabClassTaskItem{
			ID:               t.ID,
			TaskCode:         t.TaskCode,
			LessonID:         t.LessonID,
			LessonTitle:      t.LessonTitle,
			ClassLabel:       t.ClassLabel,
			Status:           effectiveStatus,
			CompletedCount:   summary.CompletedCount,
			TotalAttempts:    totalAttempts,
			AvgAccuracy:      summary.AvgAccuracy,
			FullScoreCount:   summary.FullScoreCount,
			RewardCouponCode: t.RewardCouponCode,
			RewardIssuedAt:   rewardIssuedAt,
			ExpiresAt:        t.ExpiresAt.UTC().Format(time.RFC3339),
			CreatedAt:        t.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	return items, total, nil
}

func (s *LabClassTaskService) tryIssueTeacherReward(task *models.LabClassTask, now time.Time) {
	if s == nil || s.couponRepo == nil || task == nil || strings.TrimSpace(task.RewardCouponCode) != "" {
		return
	}
	flags := LoadLabFeatureFlagsFromSetting(s.settingService)
	if !flags.TeacherRewardCouponEnabled {
		return
	}
	rule := LoadLabTeacherRewardRuleFromSetting(s.settingService)
	if !rule.Enabled {
		return
	}

	subs, err := s.repo.ListSubmissionsByTaskID(task.ID)
	if err != nil {
		return
	}
	validCount := countValidRewardSubmissions(subs, rule.MinCorrectRequired)
	if validCount < rule.Threshold {
		return
	}

	if rule.DailyIssueLimit > 0 {
		dayStart := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
		todayCount, countErr := s.repo.CountRewardIssuedSince(dayStart)
		if countErr != nil || todayCount >= int64(rule.DailyIssueLimit) {
			return
		}
	}

	var couponCode string
	for i := 0; i < 6; i++ {
		suffix, genErr := generateTaskCode(8)
		if genErr != nil {
			return
		}
		cand := "BKTCH-" + suffix
		existing, findErr := s.couponRepo.GetByCode(cand)
		if findErr != nil {
			return
		}
		if existing == nil {
			couponCode = cand
			break
		}
	}
	if couponCode == "" {
		return
	}

	scopeRefJSON := ""
	if rule.ScopeType == constants.ScopeTypeProduct && len(rule.ScopeRefIDs) > 0 {
		if b, marshalErr := json.Marshal(rule.ScopeRefIDs); marshalErr == nil {
			scopeRefJSON = string(b)
		}
	}
	startsAt := now.UTC()
	endsAt := startsAt.Add(time.Duration(rule.ValidDays) * 24 * time.Hour)
	coupon := &models.Coupon{
		Code:         couponCode,
		Type:         rule.CouponType,
		Value:        models.NewMoneyFromDecimal(decimal.NewFromFloat(rule.CouponValue).Round(2)),
		MinAmount:    models.NewMoneyFromDecimal(decimal.NewFromFloat(rule.MinAmount).Round(2)),
		MaxDiscount:  models.NewMoneyFromDecimal(decimal.NewFromFloat(rule.MaxDiscount).Round(2)),
		UsageLimit:   1,
		UsedCount:    0,
		PerUserLimit: 1,
		ScopeType:    rule.ScopeType,
		ScopeRefIDs:  scopeRefJSON,
		StartsAt:     &startsAt,
		EndsAt:       &endsAt,
		IsActive:     true,
		CreatedAt:    startsAt,
		UpdatedAt:    startsAt,
	}
	if err := s.couponRepo.Create(coupon); err != nil {
		return
	}

	summary := FormatLabCouponSummary(rule.CouponType, rule.CouponValue, rule.MinAmount)
	snapshot := models.JSON{
		"coupon_type":    rule.CouponType,
		"coupon_value":   rule.CouponValue,
		"min_amount":     rule.MinAmount,
		"max_discount":   rule.MaxDiscount,
		"valid_days":     rule.ValidDays,
		"expires_at":     endsAt.Format(time.RFC3339),
		"coupon_summary": summary,
		"shop_cta_url":   rule.ShopCTAURL,
	}
	claimed, err := s.repo.ClaimRewardCoupon(task.ID, couponCode, startsAt, snapshot)
	if err != nil || !claimed {
		// 并发下已被其他请求抢先发券：停用本次多余创建的券
		coupon.IsActive = false
		_ = s.couponRepo.Update(coupon)
	}
}

func (s *LabClassTaskService) buildRewardProgress(task *models.LabClassTask, subs []models.LabClassTaskSubmission) *LabClassTaskRewardProgress {
	if s == nil || task == nil {
		return nil
	}
	flags := LoadLabFeatureFlagsFromSetting(s.settingService)
	rule := LoadLabTeacherRewardRuleFromSetting(s.settingService)
	alreadyIssued := strings.TrimSpace(task.RewardCouponCode) != ""

	// 未注入发券依赖或规则与开关均未开启且该任务从未发过券：返回 nil，前端不渲染激励卡
	if s.couponRepo == nil && !alreadyIssued {
		return nil
	}
	if (!flags.TeacherRewardCouponEnabled || !rule.Enabled) && !alreadyIssued {
		return nil
	}

	validCount := countValidRewardSubmissions(subs, rule.MinCorrectRequired)
	remaining := rule.Threshold - validCount
	if remaining < 0 {
		remaining = 0
	}

	progress := &LabClassTaskRewardProgress{
		Enabled:       flags.TeacherRewardCouponEnabled && rule.Enabled,
		Threshold:     rule.Threshold,
		ValidCount:    validCount,
		Remaining:     remaining,
		Unlocked:      alreadyIssued,
		DisplayTitle:  rule.RenderDisplayTitle(),
		DisplayDesc:   rule.DisplayDesc,
		CouponSummary: FormatLabCouponSummary(rule.CouponType, rule.CouponValue, rule.MinAmount),
		ShopCTAURL:    rule.ShopCTAURL,
	}

	if alreadyIssued {
		progress.CouponCode = task.RewardCouponCode
		progress.Remaining = 0
		if task.RewardIssuedAt != nil {
			progress.IssuedAt = task.RewardIssuedAt.UTC().Format(time.RFC3339)
		}
		if snap := task.RewardSnapshotJSON; len(snap) > 0 {
			if exp, ok := snap["expires_at"].(string); ok && exp != "" {
				progress.ExpiresAt = exp
			}
			if sum, ok := snap["coupon_summary"].(string); ok && sum != "" {
				progress.CouponSummary = sum
			}
			if cta, ok := snap["shop_cta_url"].(string); ok && cta != "" {
				progress.ShopCTAURL = cta
			}
		}
	} else if validCount >= rule.Threshold && rule.DailyIssueLimit > 0 {
		now := s.now().UTC()
		dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		if todayCount, err := s.repo.CountRewardIssuedSince(dayStart); err == nil && todayCount >= int64(rule.DailyIssueLimit) {
			progress.DailyCapHit = true
		}
	}
	return progress
}

func countValidRewardSubmissions(subs []models.LabClassTaskSubmission, minCorrect int) int {
	valid := 0
	for _, sub := range subs {
		if sub.CorrectCount >= minCorrect {
			valid++
		}
	}
	return valid
}

func aggregateClassTaskSubmissions(subs []models.LabClassTaskSubmission) (LabClassTaskReportSummary, []LabClassTaskSeatItem, []LabClassTaskQuestionStat) {
	seatItems := make([]LabClassTaskSeatItem, 0, len(subs))
	type qAgg struct {
		attempt int
		wrong   int
		seats   []int
	}
	qMap := make(map[string]*qAgg)

	totalCorrect := 0
	totalQ := 0
	fullScoreCount := 0

	for _, sub := range subs {
		wrongIDs := extractStringSliceFromJSON(sub.WrongQIDsJSON, "ids")
		seatItems = append(seatItems, LabClassTaskSeatItem{
			SeatNo:         sub.SeatNo,
			CorrectCount:   sub.CorrectCount,
			TotalQuestions: sub.TotalQuestions,
			Stars:          sub.Stars,
			WrongQIDs:      wrongIDs,
			AttemptCount:   sub.AttemptCount,
			SubmittedAt:    sub.SubmittedAt.UTC().Format(time.RFC3339),
		})
		totalCorrect += sub.CorrectCount
		totalQ += sub.TotalQuestions
		if sub.TotalQuestions > 0 && sub.CorrectCount >= sub.TotalQuestions {
			fullScoreCount++
		}

		if len(sub.AnsweredJSON) > 0 {
			for qid, rawVal := range sub.AnsweredJSON {
				agg := qMap[qid]
				if agg == nil {
					agg = &qAgg{}
					qMap[qid] = agg
				}
				agg.attempt++
				ok, _ := rawVal.(bool)
				if !ok {
					agg.wrong++
					agg.seats = append(agg.seats, sub.SeatNo)
				}
			}
		} else {
			for _, qid := range wrongIDs {
				agg := qMap[qid]
				if agg == nil {
					agg = &qAgg{}
					qMap[qid] = agg
				}
				agg.attempt++
				agg.wrong++
				agg.seats = append(agg.seats, sub.SeatNo)
			}
		}
	}

	avgAccuracy := 0.0
	if totalQ > 0 {
		avgAccuracy = math.Round(float64(totalCorrect)*1000.0/float64(totalQ)) / 10.0
	}

	qStats := make([]LabClassTaskQuestionStat, 0, len(qMap))
	for qid, agg := range qMap {
		rate := 0.0
		if agg.attempt > 0 {
			rate = math.Round(float64(agg.wrong)*1000.0/float64(agg.attempt)) / 10.0
		}
		sort.Ints(agg.seats)
		seats := agg.seats
		if seats == nil {
			seats = []int{}
		}
		qStats = append(qStats, LabClassTaskQuestionStat{
			QuestionID:   qid,
			AttemptCount: agg.attempt,
			WrongCount:   agg.wrong,
			ErrorRate:    rate,
			WrongSeats:   seats,
		})
	}
	sort.Slice(qStats, func(i, j int) bool {
		if qStats[i].ErrorRate != qStats[j].ErrorRate {
			return qStats[i].ErrorRate > qStats[j].ErrorRate
		}
		return qStats[i].QuestionID < qStats[j].QuestionID
	})

	return LabClassTaskReportSummary{
		CompletedCount: len(subs),
		AvgAccuracy:    avgAccuracy,
		FullScoreCount: fullScoreCount,
	}, seatItems, qStats
}

func extractStringSliceFromJSON(j models.JSON, key string) []string {
	if len(j) == 0 {
		return []string{}
	}
	raw, ok := j[key]
	if !ok || raw == nil {
		return []string{}
	}
	switch v := raw.(type) {
	case []string:
		out := make([]string, len(v))
		copy(out, v)
		return out
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return []string{}
	}
}

func generateTaskCode(length int) (string, error) {
	alphabetLen := big.NewInt(int64(len(labCodeAlphabet)))
	var sb strings.Builder
	sb.Grow(length)
	for i := 0; i < length; i++ {
		n, err := rand.Int(rand.Reader, alphabetLen)
		if err != nil {
			return "", err
		}
		sb.WriteByte(labCodeAlphabet[n.Int64()])
	}
	return sb.String(), nil
}

func labClassTaskRandomHex(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func labClassTaskSHA256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func labClassTaskTruncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}
