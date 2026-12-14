// Package reservation は起床前のエアコンの予約（仕様 7.5、7.6）を表す。
// 予約は EventBridge Scheduler の 1 つの名前付きスケジュールとして持ち、同じ名前を上書きして冪等にする。
package reservation

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/snoozers/lazy-home/internal/jst"
)

// Source は予約を作ったきっかけ。
type Source string

const (
	// SourceAuto は就寝時のオートメーションからの予約。
	SourceAuto Source = "auto"
	// SourceManual はショートカットを手で実行したときの予約。
	SourceManual Source = "manual"
)

// Valid は s が既知の値かどうかを返す。
func (s Source) Valid() bool {
	return s == SourceAuto || s == SourceManual
}

// Reservation は 1 回分の起床前のエアコンの予約。
type Reservation struct {
	WakeAt   time.Time // 起床時刻（アラームの時刻）
	AirconAt time.Time // エアコンの判定と操作をする時刻
	Source   Source
	Enabled  bool // false なら取り消し済み（スケジュールは無効）
}

// ActiveAt は、now の時点でこの予約が「これから来る朝」のものかどうかを返す。
// 取り消し済みでも、起床時刻がまだ来ていなければその朝の決定として扱う（仕様 7.6 の優先順位）。
func (r Reservation) ActiveAt(now time.Time) bool {
	return r.WakeAt.After(now)
}

// Payload は Scheduler がエアコンの Lambda に渡す入力（JSON）。
type Payload struct {
	WakeAt   string `json:"wake_at"`
	AirconAt string `json:"aircon_at"`
	Source   Source `json:"source"`
}

// Payload は予約を Scheduler の入力の形にする。時刻は日本時間の RFC 3339。
func (r Reservation) Payload() Payload {
	return Payload{
		WakeAt:   r.WakeAt.In(jst.Location).Format(time.RFC3339),
		AirconAt: r.AirconAt.In(jst.Location).Format(time.RFC3339),
		Source:   r.Source,
	}
}

// ParsePayload は Scheduler の入力（JSON）を予約に戻す。Enabled は入力に含まれないので true にする。
func ParsePayload(raw []byte) (Reservation, error) {
	var p Payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return Reservation{}, fmt.Errorf("reservation: 入力を解釈できません: %w", err)
	}
	return p.Reservation()
}

// Reservation は入力を予約に戻す。
func (p Payload) Reservation() (Reservation, error) {
	wakeAt, err := time.Parse(time.RFC3339, p.WakeAt)
	if err != nil {
		return Reservation{}, fmt.Errorf("reservation: wake_at を解釈できません: %w", err)
	}
	airconAt, err := time.Parse(time.RFC3339, p.AirconAt)
	if err != nil {
		return Reservation{}, fmt.Errorf("reservation: aircon_at を解釈できません: %w", err)
	}
	if !p.Source.Valid() {
		return Reservation{}, fmt.Errorf("reservation: source が不正です: %q", p.Source)
	}
	return Reservation{WakeAt: wakeAt, AirconAt: airconAt, Source: p.Source, Enabled: true}, nil
}
