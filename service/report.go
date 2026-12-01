package service

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/cellargalaxy/geokeep/model"
	"github.com/sirupsen/logrus"
)

const (
	knotsToKmh              = 1.852
	mpsToKmh                = 3.6
	overlandIngestBatchSize = 2000
)

var ErrInvalidPayload = stderrors.New("请求报文格式非法")

func IngestOwntracks(ctx context.Context, body []byte) error {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Warn("OwnTracks 上报，解析报文异常")
		return fmt.Errorf("%w: OwnTracks 报文解析失败: %v", ErrInvalidPayload, err)
	}
	msgType, _ := raw["_type"].(string)
	if msgType != "" && msgType != "location" {
		return nil
	}
	lat, okLat := anyToFloat(raw["lat"])
	lon, okLon := anyToFloat(raw["lon"])
	ts, okTs := anyToTimestamp(raw["tst"])
	if !okLat || !okLon || !okTs {
		return nil
	}

	input := model.PointInput{
		Timestamp: ts,
		Latitude:  lat,
		Longitude: lon,
	}
	if alt, ok := anyToFloat(raw["alt"]); ok {
		input.Altitude = &alt
	}
	if acc, ok := anyToFloat(raw["acc"]); ok && acc >= 0 {
		input.Accuracy = &acc
	}
	// OwnTracks HTTP 协议 vel 单位为 km/h，负值表示无效
	if vel, ok := anyToFloat(raw["vel"]); ok && vel >= 0 {
		input.Speed = &vel
	}
	_, err := IngestPoints(ctx, []model.PointInput{input})
	return err
}

func IngestOverland(ctx context.Context, body []byte) error {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil
	}
	var locations []map[string]any
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(body, &locations); err != nil {
			logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Warn("Overland 上报，解析数组报文异常")
			return fmt.Errorf("%w: Overland 数组报文解析失败: %v", ErrInvalidPayload, err)
		}
	} else {
		var wrapper struct {
			Locations []map[string]any `json:"locations"`
		}
		if err := json.Unmarshal(body, &wrapper); err != nil {
			logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Warn("Overland 上报，解析对象报文异常")
			return fmt.Errorf("%w: Overland 对象报文解析失败: %v", ErrInvalidPayload, err)
		}
		locations = wrapper.Locations
	}

	inputs := make([]model.PointInput, 0, len(locations))
	for _, item := range locations {
		geom, _ := item["geometry"].(map[string]any)
		props, _ := item["properties"].(map[string]any)
		if geom == nil || props == nil {
			continue
		}
		// iOS 停留结束后的补报带有过去离开时间，坐标是停留中心但时间戳是补报时刻，跳过可避免轨迹折返跳点
		if isOverlandHistoricalVisit(props) {
			continue
		}
		coords, _ := geom["coordinates"].([]any)
		if len(coords) < 2 {
			continue
		}
		lon, okLon := anyToFloat(coords[0])
		lat, okLat := anyToFloat(coords[1])
		ts, okTs := anyToTimestamp(props["timestamp"])
		if !okLat || !okLon || !okTs {
			continue
		}
		input := model.PointInput{
			Timestamp: ts,
			Latitude:  lat,
			Longitude: lon,
		}
		if alt, ok := anyToFloat(props["altitude"]); ok {
			input.Altitude = &alt
		} else if len(coords) >= 3 {
			if coordAlt, ok := anyToFloat(coords[2]); ok {
				input.Altitude = &coordAlt
			}
		}
		if acc, ok := anyToFloat(props["horizontal_accuracy"]); ok && acc >= 0 {
			input.Accuracy = &acc
		}
		// Overland speed 单位为 m/s，-1 为无效占位
		if speedMps, ok := anyToFloat(props["speed"]); ok && speedMps >= 0 {
			speedKmh := math.Round(speedMps*mpsToKmh*100) / 100
			input.Speed = &speedKmh
		}
		inputs = append(inputs, input)
	}
	if len(inputs) == 0 {
		return nil
	}
	// 手机离线积攒超过单批上限时分批落库，避免超限报错导致 Overland 本地待发队列永久卡死
	for start := 0; start < len(inputs); start += overlandIngestBatchSize {
		end := start + overlandIngestBatchSize
		if end > len(inputs) {
			end = len(inputs)
		}
		if _, err := IngestPoints(ctx, inputs[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func IngestTraccar(ctx context.Context, params map[string]string, body []byte) (bool, error) {
	// 非表单请求体只要非空，就完全由 JSON 通道裁决，严禁解析失败或无坐标时回落到地址参数心跳造成静默丢点
	trimmed := strings.TrimSpace(string(body))
	if trimmed != "" {
		var raw map[string]any
		if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
			logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Warn("Traccar 上报，解析 JSON 报文异常")
			return false, fmt.Errorf("%w: Traccar 报文解析失败: %v", ErrInvalidPayload, err)
		}
		if isTraccarHeartbeatMap(raw) {
			return true, nil
		}
		if input, ok := parseTraccarJson(raw); ok {
			_, err := IngestPoints(ctx, []model.PointInput{input})
			return true, err
		}
		return false, nil
	}

	if isTraccarHeartbeatParams(params) {
		return true, nil
	}

	lat, okLat := firstStrFloat(params, "lat", "latitude")
	lon, okLon := firstStrFloat(params, "lon", "lng", "longitude")
	if !okLat || !okLon {
		return false, nil
	}
	ts, okTs := strToTimestamp(params["timestamp"])
	if !okTs {
		ts = time.Now().Unix()
	}
	input := model.PointInput{
		Timestamp: ts,
		Latitude:  lat,
		Longitude: lon,
	}
	if alt, ok := strToFloat(params["altitude"]); ok {
		input.Altitude = &alt
	}
	if acc, ok := strToFloat(params["accuracy"]); ok && acc >= 0 {
		input.Accuracy = &acc
	}
	// Traccar OsmAnd 表单协议 speed 单位为节（knots）
	if speedKnots, ok := strToFloat(params["speed"]); ok && speedKnots >= 0 {
		speedKmh := math.Round(speedKnots*knotsToKmh*100) / 100
		input.Speed = &speedKmh
	}
	_, err := IngestPoints(ctx, []model.PointInput{input})
	return true, err
}

func parseTraccarJson(raw map[string]any) (model.PointInput, bool) {
	loc, _ := raw["location"].(map[string]any)
	if loc == nil {
		lat, okLat := firstAnyFloat(raw, "lat", "latitude")
		lon, okLon := firstAnyFloat(raw, "lon", "lng", "longitude")
		if !okLat || !okLon {
			return model.PointInput{}, false
		}
		ts, okTs := anyToTimestamp(raw["timestamp"])
		if !okTs {
			ts = time.Now().Unix()
		}
		input := model.PointInput{Timestamp: ts, Latitude: lat, Longitude: lon}
		if alt, ok := anyToFloat(raw["altitude"]); ok {
			input.Altitude = &alt
		}
		if acc, ok := anyToFloat(raw["accuracy"]); ok && acc >= 0 {
			input.Accuracy = &acc
		}
		if speedKnots, ok := anyToFloat(raw["speed"]); ok && speedKnots >= 0 {
			speedKmh := math.Round(speedKnots*knotsToKmh*100) / 100
			input.Speed = &speedKmh
		}
		return input, true
	}

	coords, _ := loc["coords"].(map[string]any)
	if coords == nil {
		coords = loc
	}
	lat, okLat := firstAnyFloat(coords, "latitude", "lat")
	lon, okLon := firstAnyFloat(coords, "longitude", "lon", "lng")
	if !okLat || !okLon {
		return model.PointInput{}, false
	}
	ts, okTs := anyToTimestamp(loc["timestamp"])
	if !okTs {
		ts, okTs = anyToTimestamp(coords["timestamp"])
	}
	if !okTs {
		ts, okTs = anyToTimestamp(raw["timestamp"])
	}
	if !okTs {
		ts = time.Now().Unix()
	}

	input := model.PointInput{
		Timestamp: ts,
		Latitude:  lat,
		Longitude: lon,
	}
	if alt, ok := anyToFloat(coords["altitude"]); ok {
		input.Altitude = &alt
	}
	if acc, ok := anyToFloat(coords["accuracy"]); ok && acc >= 0 {
		input.Accuracy = &acc
	}
	// Traccar JSON 协议 coords.speed 单位为 m/s
	if speedMps, ok := anyToFloat(coords["speed"]); ok && speedMps >= 0 {
		speedKmh := math.Round(speedMps*mpsToKmh*100) / 100
		input.Speed = &speedKmh
	}
	return input, true
}

func firstStrFloat(params map[string]string, keys ...string) (float64, bool) {
	for _, key := range keys {
		if val, ok := strToFloat(params[key]); ok {
			return val, true
		}
	}
	return 0, false
}

func firstAnyFloat(raw map[string]any, keys ...string) (float64, bool) {
	for _, key := range keys {
		if val, ok := anyToFloat(raw[key]); ok {
			return val, true
		}
	}
	return 0, false
}

func isTraccarHeartbeatParams(params map[string]string) bool {
	if strings.TrimSpace(params["id"]) == "" && strings.TrimSpace(params["device_id"]) == "" {
		return false
	}
	for _, key := range []string{"lat", "lon", "lng", "latitude", "longitude"} {
		if strings.TrimSpace(params[key]) != "" {
			return false
		}
	}
	return true
}

func isTraccarHeartbeatMap(raw map[string]any) bool {
	if raw["id"] == nil && raw["device_id"] == nil {
		return false
	}
	for _, key := range []string{"location", "lat", "lon", "lng", "latitude", "longitude", "coords"} {
		if _, exists := raw[key]; exists {
			return false
		}
	}
	return true
}

func isOverlandHistoricalVisit(props map[string]any) bool {
	action, _ := props["action"].(string)
	if action != "visit" {
		return false
	}
	dep, _ := props["departure_date"].(string)
	dep = strings.TrimSpace(dep)
	if len(dep) < 4 {
		return false
	}
	year, err := strconv.Atoi(dep[:4])
	if err != nil {
		return false
	}
	// iOS CLVisit 未离开占位符使用 4001 年
	return year > 1970 && year < 3000
}

func anyToFloat(raw any) (float64, bool) {
	if raw == nil {
		return 0, false
	}
	switch val := raw.(type) {
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return 0, false
		}
		return val, true
	case int64:
		return float64(val), true
	case int:
		return float64(val), true
	case json.Number:
		num, err := val.Float64()
		if err != nil || math.IsNaN(num) || math.IsInf(num, 0) {
			return 0, false
		}
		return num, true
	case string:
		return strToFloat(val)
	}
	return 0, false
}

func strToFloat(raw string) (float64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	num, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(num) || math.IsInf(num, 0) {
		return 0, false
	}
	return num, true
}

func anyToTimestamp(raw any) (int64, bool) {
	if raw == nil {
		return 0, false
	}
	switch val := raw.(type) {
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
			return 0, false
		}
		sec := int64(val)
		if sec > 10_000_000_000 {
			sec /= 1000
		}
		return sec, true
	case int64:
		if val <= 0 {
			return 0, false
		}
		if val > 10_000_000_000 {
			val /= 1000
		}
		return val, true
	case string:
		return strToTimestamp(val)
	}
	return 0, false
}

func strToTimestamp(raw string) (int64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	if num, err := strconv.ParseInt(raw, 10, 64); err == nil && num > 0 {
		if num > 10_000_000_000 {
			num /= 1000
		}
		return num, true
	}
	if flt, err := strconv.ParseFloat(raw, 64); err == nil && flt > 0 && !math.IsNaN(flt) && !math.IsInf(flt, 0) {
		sec := int64(flt)
		if sec > 10_000_000_000 {
			sec /= 1000
		}
		return sec, true
	}
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return parsed.Unix(), true
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return parsed.Unix(), true
	}
	return 0, false
}
