package tool

import (
	"math"

	"github.com/cellargalaxy/geokeep/model"
)

const (
	AnomalyContextPoints      = 6
	anomalyMaxRunPoints       = 5
	anomalyAbsurdAccuracyM    = 10000.0
	anomalyTeleportMeters     = 1000.0
	anomalyMaxCruiseSpeedKmh  = 2500.0
	anomalyMaxDetourSpeedKmh  = 300.0
	anomalyStayRadiusMeters   = 25000.0
	anomalyMinExcursionMeters = 50000.0
	anomalyMaxExcursionSec    = 1800
)

func IsValidCoordinate(lat, lon float64) bool {
	if math.IsNaN(lat) || math.IsInf(lat, 0) || math.IsNaN(lon) || math.IsInf(lon, 0) {
		return false
	}
	return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180
}

func IsIntrinsicAnomaly(point *model.Point) bool {
	if point == nil {
		return true
	}
	if !IsValidCoordinate(point.Latitude, point.Longitude) {
		return true
	}
	if point.Latitude == 0 && point.Longitude == 0 {
		return true
	}
	if point.Accuracy != nil && *point.Accuracy > anomalyAbsurdAccuracyM {
		return true
	}
	return false
}

// 对按 (timestamp, id) 升序排列的正常点上下文窗口执行滑动漂移校验，
// 返回命中高置信度漂移规则的位置点 ID 列表。
func DetectWindowAnomalies(stream []*model.Point) []int64 {
	if len(stream) < 3 {
		return nil
	}
	cruiseLimitMps := anomalyMaxCruiseSpeedKmh / 3.6
	detourLimitMps := anomalyMaxDetourSpeedKmh / 3.6

	displaced := make(map[int64]bool)
	var flagged []int64
	active := stream

	// 先检短窗口再检长窗口：每轮剔除已标记漂移点后重置回单点窗口重扫，
	// 既防止残留漂移点漏判，也防止残留漂移点被更长窗口裹挟误伤相邻正常点
	for runLen := 1; runLen <= anomalyMaxRunPoints; runLen++ {
		windowSize := runLen + 2
		if len(active) < windowSize {
			break
		}
		roundFlagged := false
		for start := 0; start <= len(active)-windowSize; start++ {
			prev := active[start]
			next := active[start+windowSize-1]
			if displaced[prev.Id] || displaced[next.Id] {
				continue
			}

			run := active[start+1 : start+windowSize-1]
			hasDisplaced := false
			for _, point := range run {
				if displaced[point.Id] {
					hasDisplaced = true
					break
				}
			}
			if hasDisplaced {
				continue
			}

			if !isDisplacedRun(prev, run, next, cruiseLimitMps, detourLimitMps) {
				continue
			}
			for _, point := range run {
				displaced[point.Id] = true
				flagged = append(flagged, point.Id)
			}
			roundFlagged = true
		}
		if roundFlagged {
			filtered := make([]*model.Point, 0, len(active))
			for _, point := range active {
				if !displaced[point.Id] {
					filtered = append(filtered, point)
				}
			}
			active = filtered
			runLen = 0
		}
	}
	return flagged
}

func isDisplacedRun(prev *model.Point, run []*model.Point, next *model.Point, cruiseLimitMps, detourLimitMps float64) bool {
	first := run[0]
	last := run[len(run)-1]

	entryDist := HaversineMeters(prev.Latitude, prev.Longitude, first.Latitude, first.Longitude)
	exitDist := HaversineMeters(last.Latitude, last.Longitude, next.Latitude, next.Longitude)
	directDist := HaversineMeters(prev.Latitude, prev.Longitude, next.Latitude, next.Longitude)
	extraDist := entryDist + exitDist - directDist
	entryDt := first.Timestamp - prev.Timestamp
	exitDt := next.Timestamp - last.Timestamp

	// 同秒瞬移：必须确认偏离发生在中间子段而非相邻锚点，避免单侧触发误杀同秒正常点并放过真正漂移点
	if extraDist > anomalyTeleportMeters {
		if (entryDt == 0 && entryDist > anomalyTeleportMeters && exitDist > directDist) ||
			(exitDt == 0 && exitDist > anomalyTeleportMeters && entryDist > directDist) {
			return true
		}
	}

	// 双边不可能超速：进入与离开两段速度均超过民航客机巡航速度上限
	if entryDt > 0 && exitDt > 0 {
		entrySpeed := entryDist / float64(entryDt)
		exitSpeed := exitDist / float64(exitDt)
		if entrySpeed > cruiseLimitMps && exitSpeed > cruiseLimitMps {
			return true
		}
	}

	// 折返绕路超速：直线航班额外绕路趋近于零，基站跳变往返会产生近两倍跳距绕路
	totalDt := next.Timestamp - prev.Timestamp
	if totalDt > 0 {
		if extraDist > 0 && extraDist/float64(totalDt) > detourLimitMps {
			return true
		}
	}

	// 短时矛盾远跳：前后锚点位于同一停留范围，中间子段远跳且未长时间停留
	dwell := last.Timestamp - first.Timestamp
	if directDist <= anomalyStayRadiusMeters &&
		dwell <= anomalyMaxExcursionSec &&
		entryDist > anomalyMinExcursionMeters &&
		exitDist > anomalyMinExcursionMeters {
		return true
	}

	return false
}
