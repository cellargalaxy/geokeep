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

	// 先检短窗口再检长窗口：单个或短串漂移被标记后，不再被更长窗口裹挟误伤相邻正常点
	for runLen := 1; runLen <= anomalyMaxRunPoints; runLen++ {
		windowSize := runLen + 2
		if len(stream) < windowSize {
			break
		}
		for start := 0; start <= len(stream)-windowSize; start++ {
			prev := stream[start]
			next := stream[start+windowSize-1]
			if displaced[prev.Id] || displaced[next.Id] {
				continue
			}

			run := stream[start+1 : start+windowSize-1]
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
		}
	}
	return flagged
}

func isDisplacedRun(prev *model.Point, run []*model.Point, next *model.Point, cruiseLimitMps, detourLimitMps float64) bool {
	first := run[0]
	last := run[len(run)-1]

	entryDist := HaversineMeters(prev.Latitude, prev.Longitude, first.Latitude, first.Longitude)
	exitDist := HaversineMeters(last.Latitude, last.Longitude, next.Latitude, next.Longitude)
	entryDt := first.Timestamp - prev.Timestamp
	exitDt := next.Timestamp - last.Timestamp

	// 同秒瞬移：与前后锚点任一侧同秒但位移超过一千米
	if (entryDt == 0 && entryDist > anomalyTeleportMeters) || (exitDt == 0 && exitDist > anomalyTeleportMeters) {
		return true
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
	directDist := HaversineMeters(prev.Latitude, prev.Longitude, next.Latitude, next.Longitude)
	if totalDt > 0 {
		extraDist := entryDist + exitDist - directDist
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
