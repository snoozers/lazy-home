package reservation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/scheduler"
	"github.com/aws/aws-sdk-go-v2/service/scheduler/types"

	"github.com/snoozers/lazy-home/internal/jst"
)

const (
	// atLayout は at 式の時刻の書式（タイムゾーンは ScheduleExpressionTimezone で指定する）。
	atLayout = "2006-01-02T15:04:05"

	// retryAttempts は Lambda の呼び出しに失敗したときに Scheduler が再試行する回数。
	// エアコンへの操作は同じ設定を送るだけなので、繰り返しても害はない。
	retryAttempts = 2

	// maxEventAgeSeconds は再試行をあきらめるまでの時間。起床に間に合わない再試行はしない。
	maxEventAgeSeconds = 15 * 60
)

// SchedulerAPI は *scheduler.Client が満たす、スケジュールを読み書きするインターフェース。
type SchedulerAPI interface {
	GetSchedule(ctx context.Context, params *scheduler.GetScheduleInput, optFns ...func(*scheduler.Options)) (*scheduler.GetScheduleOutput, error)
	CreateSchedule(ctx context.Context, params *scheduler.CreateScheduleInput, optFns ...func(*scheduler.Options)) (*scheduler.CreateScheduleOutput, error)
	UpdateSchedule(ctx context.Context, params *scheduler.UpdateScheduleInput, optFns ...func(*scheduler.Options)) (*scheduler.UpdateScheduleOutput, error)
}

// StoreSettings は予約を置くスケジュールと、その呼び出し先。template.yaml から環境変数で渡す。
type StoreSettings struct {
	GroupName    string // スケジュールグループ
	ScheduleName string // 予約を置く 1 つのスケジュールの名前
	TargetArn    string // エアコンの Lambda の ARN
	RoleArn      string // Scheduler が Lambda を呼ぶときに引き受けるロール
}

// SchedulerStore は予約を EventBridge Scheduler の 1 つの名前付きスケジュールに置く。
// 置き場所が 1 つなので、何度書いても最後に書いたものだけが残る（冪等）。
type SchedulerStore struct {
	api      SchedulerAPI
	settings StoreSettings
}

// NewSchedulerStore は SchedulerStore を生成する。
func NewSchedulerStore(api SchedulerAPI, settings StoreSettings) *SchedulerStore {
	return &SchedulerStore{api: api, settings: settings}
}

// Get は今の予約を返す。スケジュールがまだ無ければ found は false。
func (s *SchedulerStore) Get(ctx context.Context) (Reservation, bool, error) {
	out, err := s.api.GetSchedule(ctx, &scheduler.GetScheduleInput{
		Name:      aws.String(s.settings.ScheduleName),
		GroupName: aws.String(s.settings.GroupName),
	})
	var notFound *types.ResourceNotFoundException
	if errors.As(err, &notFound) {
		return Reservation{}, false, nil
	}
	if err != nil {
		return Reservation{}, false, fmt.Errorf("reservation: スケジュールを読めません: %w", err)
	}
	if out.Target == nil {
		return Reservation{}, false, fmt.Errorf("reservation: スケジュールに呼び出し先がありません")
	}

	r, err := ParsePayload([]byte(aws.ToString(out.Target.Input)))
	if err != nil {
		return Reservation{}, false, err
	}
	r.Enabled = out.State == types.ScheduleStateEnabled
	return r, true, nil
}

// Put は予約を書き込む（無ければ作り、あれば上書きする）。r.Enabled が false なら無効にして置く。
func (s *SchedulerStore) Put(ctx context.Context, r Reservation) error {
	payload, err := json.Marshal(r.Payload())
	if err != nil {
		return fmt.Errorf("reservation: 入力を作れません: %w", err)
	}

	state := types.ScheduleStateEnabled
	if !r.Enabled {
		state = types.ScheduleStateDisabled
	}
	expression := "at(" + r.AirconAt.In(jst.Location).Format(atLayout) + ")"
	target := &types.Target{
		Arn:     aws.String(s.settings.TargetArn),
		RoleArn: aws.String(s.settings.RoleArn),
		Input:   aws.String(string(payload)),
		RetryPolicy: &types.RetryPolicy{
			MaximumRetryAttempts:     aws.Int32(retryAttempts),
			MaximumEventAgeInSeconds: aws.Int32(maxEventAgeSeconds),
		},
	}
	window := &types.FlexibleTimeWindow{Mode: types.FlexibleTimeWindowModeOff}

	_, err = s.api.UpdateSchedule(ctx, &scheduler.UpdateScheduleInput{
		Name:                       aws.String(s.settings.ScheduleName),
		GroupName:                  aws.String(s.settings.GroupName),
		ScheduleExpression:         aws.String(expression),
		ScheduleExpressionTimezone: aws.String(jst.TimezoneName),
		FlexibleTimeWindow:         window,
		Target:                     target,
		State:                      state,
		ActionAfterCompletion:      types.ActionAfterCompletionNone,
	})
	var notFound *types.ResourceNotFoundException
	if !errors.As(err, &notFound) {
		if err != nil {
			return fmt.Errorf("reservation: スケジュールを更新できません: %w", err)
		}
		return nil
	}

	// 初めての書き込み。スケジュールを作る。
	_, err = s.api.CreateSchedule(ctx, &scheduler.CreateScheduleInput{
		Name:                       aws.String(s.settings.ScheduleName),
		GroupName:                  aws.String(s.settings.GroupName),
		ScheduleExpression:         aws.String(expression),
		ScheduleExpressionTimezone: aws.String(jst.TimezoneName),
		FlexibleTimeWindow:         window,
		Target:                     target,
		State:                      state,
		ActionAfterCompletion:      types.ActionAfterCompletionNone,
	})
	if err != nil {
		return fmt.Errorf("reservation: スケジュールを作れません: %w", err)
	}
	return nil
}
