package service

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/repository"

	"github.com/glebarez/sqlite"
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
