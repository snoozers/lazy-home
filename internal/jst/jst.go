// Package jst は日本時間（Asia/Tokyo）を扱う。日本には夏時間がないので、固定の +09:00 で表す
// （Lambda の実行環境にタイムゾーンのデータが無くても動くように、time.LoadLocation は使わない）。
package jst

import "time"

// Location は日本時間。
var Location = time.FixedZone("Asia/Tokyo", 9*60*60)

// TimezoneName は EventBridge Scheduler などに渡す IANA のタイムゾーン名。
const TimezoneName = "Asia/Tokyo"
