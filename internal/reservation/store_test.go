package reservation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/scheduler"
	"github.com/aws/aws-sdk-go-v2/service/scheduler/types"

	"github.com/snoozers/lazy-home/internal/jst"
)

var testSettings = StoreSettings{
	GroupName:    "lazy-home",
	ScheduleName: "lazy-home-aircon",
	TargetArn:    "arn:aws:lambda:ap-northeast-1:000000000000:function:lazy-home-aircon",
	RoleArn:      "arn:aws:iam::000000000000:role/lazy-home-AirconSchedulerRole-x",
}

// fakeScheduler は 1 つのスケジュールだけを持つ Scheduler の fake。
type fakeScheduler struct {
	exists  bool
	update  *scheduler.UpdateScheduleInput
	create  *scheduler.CreateScheduleInput
	state   types.ScheduleState
	input   string
	getErr  error
	putErr  error
	creates int
	updates int
}

func (f *fakeScheduler) GetSchedule(_ context.Context, in *scheduler.GetScheduleInput, _ ...func(*scheduler.Options)) (*scheduler.GetScheduleOutput, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	if !f.exists {
		return nil, &types.ResourceNotFoundException{Message: aws.String("not found")}
	}
	return &scheduler.GetScheduleOutput{Name: in.Name, State: f.state, Target: &types.Target{Input: aws.String(f.input)}}, nil
}

func (f *fakeScheduler) CreateSchedule(_ context.Context, in *scheduler.CreateScheduleInput, _ ...func(*scheduler.Options)) (*scheduler.CreateScheduleOutput, error) {
	f.creates++
	if f.putErr != nil {
		return nil, f.putErr
	}
	f.create, f.exists, f.state, f.input = in, true, in.State, aws.ToString(in.Target.Input)
	return &scheduler.CreateScheduleOutput{}, nil
}

func (f *fakeScheduler) UpdateSchedule(_ context.Context, in *scheduler.UpdateScheduleInput, _ ...func(*scheduler.Options)) (*scheduler.UpdateScheduleOutput, error) {
	f.updates++
	if !f.exists {
		return nil, &types.ResourceNotFoundException{Message: aws.String("not found")}
	}
	if f.putErr != nil {
		return nil, f.putErr
	}
	f.update, f.state, f.input = in, in.State, aws.ToString(in.Target.Input)
	return &scheduler.UpdateScheduleOutput{}, nil
}

func jstTime(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, jst.Location)
	if err != nil {
		panic(fmt.Sprintf("bad test time %q: %v", s, err))
	}
	return t
}

func sampleReservation() Reservation {
	return Reservation{WakeAt: jstTime("2026-12-15 06:30"), AirconAt: jstTime("2026-12-15 05:45"), Source: SourceAuto, Enabled: true}
}

func TestSchedulerStore_PutCreatesScheduleTheFirstTime(t *testing.T) {
	t.Parallel()

	// Arrange
	fake := &fakeScheduler{}
	store := NewSchedulerStore(fake, testSettings)

	// Act
	err := store.Put(context.Background(), sampleReservation())

	// Assert
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if fake.creates != 1 || fake.create == nil {
		t.Fatalf("CreateSchedule called %d times, want 1", fake.creates)
	}
	in := fake.create
	if aws.ToString(in.Name) != "lazy-home-aircon" || aws.ToString(in.GroupName) != "lazy-home" {
		t.Errorf("name/group = %s/%s", aws.ToString(in.Name), aws.ToString(in.GroupName))
	}
	if got := aws.ToString(in.ScheduleExpression); got != "at(2026-12-15T05:45:00)" {
		t.Errorf("ScheduleExpression = %q", got)
	}
	if aws.ToString(in.ScheduleExpressionTimezone) != "Asia/Tokyo" {
		t.Errorf("timezone = %q", aws.ToString(in.ScheduleExpressionTimezone))
	}
	if in.State != types.ScheduleStateEnabled || in.FlexibleTimeWindow.Mode != types.FlexibleTimeWindowModeOff {
		t.Errorf("state/window = %s/%s", in.State, in.FlexibleTimeWindow.Mode)
	}
	if aws.ToString(in.Target.Arn) != testSettings.TargetArn || aws.ToString(in.Target.RoleArn) != testSettings.RoleArn {
		t.Errorf("target = %+v", in.Target)
	}
	var p Payload
	if err := json.Unmarshal([]byte(aws.ToString(in.Target.Input)), &p); err != nil {
		t.Fatalf("input is not JSON: %v", err)
	}
	want := Payload{WakeAt: "2026-12-15T06:30:00+09:00", AirconAt: "2026-12-15T05:45:00+09:00", Source: SourceAuto}
	if p != want {
		t.Errorf("input = %+v, want %+v", p, want)
	}
}

func TestSchedulerStore_PutOverwritesTheSameSchedule(t *testing.T) {
	t.Parallel()

	// Arrange: 一度置いたあとに、時刻を変えてもう一度置く
	fake := &fakeScheduler{}
	store := NewSchedulerStore(fake, testSettings)
	if err := store.Put(context.Background(), sampleReservation()); err != nil {
		t.Fatal(err)
	}
	changed := Reservation{WakeAt: jstTime("2026-12-15 07:00"), AirconAt: jstTime("2026-12-15 06:15"), Source: SourceManual, Enabled: true}

	// Act
	err := store.Put(context.Background(), changed)

	// Assert
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if fake.creates != 1 || fake.update == nil {
		t.Fatalf("creates=%d update=%v, want 1 create then an update", fake.creates, fake.update)
	}
	if got := aws.ToString(fake.update.ScheduleExpression); got != "at(2026-12-15T06:15:00)" {
		t.Errorf("ScheduleExpression = %q", got)
	}
	got, found, err := store.Get(context.Background())
	if err != nil || !found {
		t.Fatalf("Get() = %v, %v", found, err)
	}
	if !got.WakeAt.Equal(changed.WakeAt) || !got.AirconAt.Equal(changed.AirconAt) || got.Source != SourceManual || !got.Enabled {
		t.Errorf("Get() = %+v, want %+v", got, changed)
	}
}

func TestSchedulerStore_PutDisabled(t *testing.T) {
	t.Parallel()

	// Arrange
	fake := &fakeScheduler{}
	store := NewSchedulerStore(fake, testSettings)
	r := sampleReservation()
	r.Enabled = false

	// Act
	if err := store.Put(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	got, _, err := store.Get(context.Background())

	// Assert
	if err != nil {
		t.Fatal(err)
	}
	if fake.state != types.ScheduleStateDisabled || got.Enabled {
		t.Errorf("state = %s, Enabled = %v; want DISABLED, false", fake.state, got.Enabled)
	}
}

func TestSchedulerStore_GetNotFound(t *testing.T) {
	t.Parallel()

	_, found, err := NewSchedulerStore(&fakeScheduler{}, testSettings).Get(context.Background())

	if err != nil || found {
		t.Errorf("Get() found=%v err=%v, want false, nil", found, err)
	}
}

func TestSchedulerStore_Errors(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	if _, _, err := NewSchedulerStore(&fakeScheduler{getErr: boom}, testSettings).Get(context.Background()); !errors.Is(err, boom) {
		t.Errorf("Get() error = %v, want boom", err)
	}
	if _, _, err := NewSchedulerStore(&fakeScheduler{exists: true, input: "not json"}, testSettings).Get(context.Background()); err == nil {
		t.Error("Get() with broken input: error = nil, want error")
	}
	if err := NewSchedulerStore(&fakeScheduler{exists: true, putErr: boom}, testSettings).Put(context.Background(), sampleReservation()); !errors.Is(err, boom) {
		t.Errorf("Put() update error = %v, want boom", err)
	}
	if err := NewSchedulerStore(&fakeScheduler{putErr: boom}, testSettings).Put(context.Background(), sampleReservation()); !errors.Is(err, boom) {
		t.Errorf("Put() create error = %v, want boom", err)
	}
}

func TestPayload_RoundTripAndValidation(t *testing.T) {
	t.Parallel()

	raw, _ := json.Marshal(sampleReservation().Payload())
	got, err := ParsePayload(raw)
	if err != nil {
		t.Fatalf("ParsePayload() error = %v", err)
	}
	if want := sampleReservation(); !got.WakeAt.Equal(want.WakeAt) || !got.AirconAt.Equal(want.AirconAt) || got.Source != want.Source || !got.Enabled {
		t.Errorf("ParsePayload() = %+v, want %+v", got, want)
	}

	for name, raw := range map[string]string{
		"bad wake_at":   `{"wake_at":"x","aircon_at":"2026-12-15T05:45:00+09:00","source":"auto"}`,
		"bad aircon_at": `{"wake_at":"2026-12-15T06:30:00+09:00","aircon_at":"x","source":"auto"}`,
		"bad source":    `{"wake_at":"2026-12-15T06:30:00+09:00","aircon_at":"2026-12-15T05:45:00+09:00","source":"x"}`,
		"not json":      `x`,
	} {
		if _, err := ParsePayload([]byte(raw)); err == nil {
			t.Errorf("%s: ParsePayload() error = nil, want error", name)
		}
	}
}

func TestReservation_ActiveAt(t *testing.T) {
	t.Parallel()

	r := sampleReservation()
	if !r.ActiveAt(jstTime("2026-12-14 23:00")) {
		t.Error("前の晩には有効であるべき")
	}
	if r.ActiveAt(jstTime("2026-12-15 06:30")) {
		t.Error("起床時刻を過ぎたら有効でないべき")
	}
}
