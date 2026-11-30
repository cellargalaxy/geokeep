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
