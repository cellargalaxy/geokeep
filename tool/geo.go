package tool

import (
	"math"

	"github.com/cellargalaxy/geokeep/model"
)

const (
	earthRadiusMeters      = 6371000.0
	DefaultTrackGapSeconds = 1800
	DefaultTrackGapMeters  = 25000.0
	MaxMapPolylineVertices = 25000
	MaxMapMarkerPoints     = 15000
)

func HaversineMeters(lat1, lon1, lat2, lon2 float64) float64 {
	if lat1 == lat2 && lon1 == lon2 {
		return 0
	}
	lat1Rad := lat1 * math.Pi / 180
	lat2Rad := lat2 * math.Pi / 180
	dLat := (lat2 - lat1) * math.Pi / 180
	dLon := (lon2 - lon1) * math.Pi / 180

	sinLat := math.Sin(dLat / 2)
	sinLon := math.Sin(dLon / 2)
	a := sinLat*sinLat + math.Cos(lat1Rad)*math.Cos(lat2Rad)*sinLon*sinLon
	if a > 1 {
		a = 1
	}
	return 2 * earthRadiusMeters * math.Asin(math.Sqrt(a))
}

func SegmentPoints(points []*model.Point, maxGapSeconds int64, maxGapMeters float64) [][]*model.Point {
	if len(points) == 0 {
		return nil
	}
	if maxGapSeconds <= 0 {
		maxGapSeconds = DefaultTrackGapSeconds
	}
	if maxGapMeters <= 0 {
		maxGapMeters = DefaultTrackGapMeters
	}

	var segments [][]*model.Point
	current := []*model.Point{points[0]}
	for i := 1; i < len(points); i++ {
		prev := points[i-1]
		curr := points[i]
		dt := curr.Timestamp - prev.Timestamp
		dist := HaversineMeters(prev.Latitude, prev.Longitude, curr.Latitude, curr.Longitude)
		if dt > maxGapSeconds || dist > maxGapMeters {
			segments = append(segments, current)
			current = []*model.Point{curr}
			continue
		}
		current = append(current, curr)
	}
	segments = append(segments, current)
	return segments
}

func CalcPointStats(allPoints []*model.Point, normalSegments [][]*model.Point) model.PointStats {
	var stats model.PointStats
	stats.PointCount = int64(len(allPoints))

	var firstTs, lastTs int64
	hasNormal := false
	for _, point := range allPoints {
		if point.Anomaly {
			stats.AnomalyCount++
			continue
		}
		stats.NormalCount++
		if !hasNormal {
			firstTs = point.Timestamp
			lastTs = point.Timestamp
			hasNormal = true
		} else {
			if point.Timestamp < firstTs {
				firstTs = point.Timestamp
			}
			if point.Timestamp > lastTs {
				lastTs = point.Timestamp
			}
		}
	}
	if hasNormal {
		stats.DurationSeconds = lastTs - firstTs
	} else if len(allPoints) > 1 {
		stats.DurationSeconds = allPoints[len(allPoints)-1].Timestamp - allPoints[0].Timestamp
	}

	for _, segment := range normalSegments {
		for i := 1; i < len(segment); i++ {
			stats.DistanceMeters += HaversineMeters(
				segment[i-1].Latitude, segment[i-1].Longitude,
				segment[i].Latitude, segment[i].Longitude,
			)
		}
	}
	return stats
}

func BuildMapSegments(segments [][]*model.Point, maxVertices int) ([][][2]float64, bool) {
	if len(segments) == 0 {
		return [][][2]float64{}, false
	}

	raw := make([][][2]float64, 0, len(segments))
	for _, segment := range segments {
		if len(segment) < 2 {
			continue
		}
		coords := make([][2]float64, len(segment))
		for i, point := range segment {
			coords[i] = [2]float64{point.Longitude, point.Latitude}
		}
		raw = append(raw, coords)
	}
	return SimplifyMapSegments(raw, maxVertices)
}

func SimplifyMapSegments(raw [][][2]float64, maxVertices int) ([][][2]float64, bool) {
	if len(raw) == 0 {
		return [][][2]float64{}, false
	}
	if maxVertices <= 0 {
		maxVertices = MaxMapPolylineVertices
	}

	totalVertices := 0
	for _, coords := range raw {
		totalVertices += len(coords)
	}
	if totalVertices <= maxVertices {
		return raw, false
	}

	epsilon := 0.00005
	current := raw
	for attempt := 0; attempt < 12; attempt++ {
		next := make([][][2]float64, 0, len(current))
		vertexCount := 0
		for _, coords := range current {
			simplified := SimplifyPolyline(coords, epsilon)
			next = append(next, simplified)
			vertexCount += len(simplified)
		}
		current = next
		if vertexCount <= maxVertices {
			return current, true
		}
		epsilon *= 2
	}
	return current, true
}

func DownsamplePoints(points []*model.Point, maxPoints int) ([]*model.Point, bool) {
	if maxPoints <= 0 || len(points) <= maxPoints {
		return points, false
	}
	if maxPoints == 1 {
		return []*model.Point{points[0]}, true
	}
	result := make([]*model.Point, 0, maxPoints)
	step := float64(len(points)-1) / float64(maxPoints-1)
	for i := 0; i < maxPoints; i++ {
		index := int(math.Round(float64(i) * step))
		if index >= len(points) {
			index = len(points) - 1
		}
		result = append(result, points[index])
	}
	return result, true
}

// 地图展示抽稀时将正常点与异常噪点分开配额，避免稀疏异常噪点在均匀抽稀时被大量丢弃
func DownsampleMapPoints(points []*model.Point, maxPoints int) ([]*model.Point, bool) {
	if maxPoints <= 0 || len(points) <= maxPoints {
		return points, false
	}
	normals := make([]*model.Point, 0, len(points))
	anomalies := make([]*model.Point, 0)
	for _, point := range points {
		if point.Anomaly {
			anomalies = append(anomalies, point)
		} else {
			normals = append(normals, point)
		}
	}
	if len(anomalies) == 0 {
		return DownsamplePoints(normals, maxPoints)
	}
	if len(normals) == 0 {
		return DownsamplePoints(anomalies, maxPoints)
	}
	return MergeDownsampledMapPoints(normals, anomalies, maxPoints)
}

func MergeDownsampledMapPoints(normals, anomalies []*model.Point, maxPoints int) ([]*model.Point, bool) {
	if maxPoints <= 0 {
		maxPoints = MaxMapMarkerPoints
	}
	anomalyCap := maxPoints / 3
	if anomalyCap < 1 {
		anomalyCap = 1
	}
	keptAnomalies, simplifiedAnom := DownsamplePoints(anomalies, anomalyCap)
	normalBudget := maxPoints - len(keptAnomalies)
	if normalBudget < 1 {
		normalBudget = 1
	}
	keptNormals, simplifiedNorm := DownsamplePoints(normals, normalBudget)

	merged := make([]*model.Point, 0, len(keptNormals)+len(keptAnomalies))
	i, j := 0, 0
	for i < len(keptNormals) && j < len(keptAnomalies) {
		n := keptNormals[i]
		a := keptAnomalies[j]
		if n.Timestamp < a.Timestamp || (n.Timestamp == a.Timestamp && n.Id <= a.Id) {
			merged = append(merged, n)
			i++
		} else {
			merged = append(merged, a)
			j++
		}
	}
	merged = append(merged, keptNormals[i:]...)
	merged = append(merged, keptAnomalies[j:]...)
	return merged, simplifiedNorm || simplifiedAnom
}

// 迭代式 Ramer-Douglas-Peucker 简化，避免超长轨迹递归爆栈
func SimplifyPolyline(coords [][2]float64, epsilon float64) [][2]float64 {
	if len(coords) <= 2 || epsilon <= 0 {
		return coords
	}
	keep := make([]bool, len(coords))
	keep[0] = true
	keep[len(coords)-1] = true

	type span struct{ start, end int }
	stack := []span{{0, len(coords) - 1}}
	for len(stack) > 0 {
		curr := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		maxDist := -1.0
		maxIndex := curr.start
		for i := curr.start + 1; i < curr.end; i++ {
			dist := perpendicularDistance(coords[i], coords[curr.start], coords[curr.end])
			if dist > maxDist {
				maxDist = dist
				maxIndex = i
			}
		}
		if maxDist > epsilon {
			keep[maxIndex] = true
			stack = append(stack, span{curr.start, maxIndex}, span{maxIndex, curr.end})
		}
	}

	result := make([][2]float64, 0, len(coords)/2)
	for i, ok := range keep {
		if ok {
			result = append(result, coords[i])
		}
	}
	return result
}

func perpendicularDistance(point, start, end [2]float64) float64 {
	dx := end[0] - start[0]
	dy := end[1] - start[1]
	if dx == 0 && dy == 0 {
		return math.Hypot(point[0]-start[0], point[1]-start[1])
	}
	t := ((point[0]-start[0])*dx + (point[1]-start[1])*dy) / (dx*dx + dy*dy)
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	projX := start[0] + t*dx
	projY := start[1] + t*dy
	return math.Hypot(point[0]-projX, point[1]-projY)
}
