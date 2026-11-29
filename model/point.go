package model

import (
	"github.com/cellargalaxy/go_common/util"
)

const (
	ExportFormatGpx     = "gpx"
	ExportFormatGeojson = "geojson"
)

const (
	SortTimestampAsc  = "timestamp asc"
	SortTimestampDesc = "timestamp desc"
)

type Point struct {
	Id        int64    `gorm:"primaryKey;autoIncrement" json:"id"`
	Timestamp int64    `gorm:"not null;index:idx_point_timestamp;index:idx_point_ts_anomaly,priority:1;uniqueIndex:idx_point_unique,priority:1" json:"timestamp"`
	Latitude  float64  `gorm:"not null;uniqueIndex:idx_point_unique,priority:2" json:"latitude"`
	Longitude float64  `gorm:"not null;uniqueIndex:idx_point_unique,priority:3" json:"longitude"`
	Speed     *float64 `json:"speed,omitempty"`
	Altitude  *float64 `json:"altitude,omitempty"`
	Accuracy  *float64 `json:"accuracy,omitempty"`
	Anomaly   bool     `gorm:"not null;default:false;index:idx_point_ts_anomaly,priority:2" json:"anomaly"`
}

func (this Point) TableName() string {
	return "point"
}

func (this Point) String() string {
	return util.JsonStruct2Str(this)
}

type PointInput struct {
	Timestamp int64    `json:"timestamp"`
	Latitude  float64  `json:"latitude"`
	Longitude float64  `json:"longitude"`
	Speed     *float64 `json:"speed,omitempty"`
	Altitude  *float64 `json:"altitude,omitempty"`
	Accuracy  *float64 `json:"accuracy,omitempty"`
}

type PointInquiry struct {
	StartTime      int64  `json:"start_time"`
	EndTime        int64  `json:"end_time"`
	IncludeAnomaly bool   `json:"include_anomaly"`
	Sort           string `json:"sort"`
	Page           int    `json:"page"`
	PageSize       int    `json:"page_size"`
}

type PointSelectResp struct {
	List  []*Point `json:"list"`
	Total int64    `json:"total"`
}

type PointMapReq struct {
	StartTime      int64 `json:"start_time"`
	EndTime        int64 `json:"end_time"`
	IncludeAnomaly bool  `json:"include_anomaly"`
}

type PointStats struct {
	PointCount      int64   `json:"point_count"`
	NormalCount     int64   `json:"normal_count"`
	AnomalyCount    int64   `json:"anomaly_count"`
	DistanceMeters  float64 `json:"distance_meters"`
	DurationSeconds int64   `json:"duration_seconds"`
	Simplified      bool    `json:"simplified"`
}

type PointMapResp struct {
	Points   []*Point       `json:"points"`
	Segments [][][2]float64 `json:"segments"`
	Stats    PointStats     `json:"stats"`
}

type PointCalendarReq struct {
	Year           int  `json:"year"`
	Month          int  `json:"month"`
	TzOffsetMin    int  `json:"tz_offset_min"`
	IncludeAnomaly bool `json:"include_anomaly"`
}

type PointCalendarResp struct {
	Dates []string `json:"dates"`
}

type PointBatchInsertReq struct {
	Points []PointInput `json:"points"`
}

type PointBatchInsertResp struct {
	Inserted  int64 `json:"inserted"`
	Skipped   int64 `json:"skipped"`
	Anomalies int64 `json:"anomalies"`
}

type PointDeleteReq struct {
	Ids []int64 `json:"ids"`
}

type PointDeleteResp struct {
	Deleted int64 `json:"deleted"`
}
