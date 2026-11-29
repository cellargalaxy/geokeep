package tool

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/cellargalaxy/geokeep/model"
	"github.com/pkg/errors"
)

type GpxStreamWriter struct {
	writer       io.Writer
	startedSeg   bool
	lastPoint    *model.Point
	headerClosed bool
}

func NewGpxStreamWriter(writer io.Writer) *GpxStreamWriter {
	return &GpxStreamWriter{writer: writer}
}

func (this *GpxStreamWriter) WriteHeader() error {
	_, err := io.WriteString(this.writer, `<?xml version="1.0" encoding="UTF-8"?>`+"\n"+
		`<gpx version="1.1" creator="GeoKeep" xmlns="http://www.topografix.com/GPX/1/1">`+"\n"+
		"  <trk>\n    <name>GeoKeep Export</name>\n")
	return err
}

func (this *GpxStreamWriter) WritePoint(point *model.Point) error {
	if point == nil {
		return nil
	}
	needNewSeg := !this.startedSeg
	if this.lastPoint != nil {
		dt := point.Timestamp - this.lastPoint.Timestamp
		dist := HaversineMeters(this.lastPoint.Latitude, this.lastPoint.Longitude, point.Latitude, point.Longitude)
		if dt > DefaultTrackGapSeconds || dist > DefaultTrackGapMeters {
			needNewSeg = true
		}
	}
	if needNewSeg {
		if this.startedSeg {
			if _, err := io.WriteString(this.writer, "    </trkseg>\n"); err != nil {
				return err
			}
		}
		if _, err := io.WriteString(this.writer, "    <trkseg>\n"); err != nil {
			return err
		}
		this.startedSeg = true
	}

	var buf strings.Builder
	fmt.Fprintf(&buf, `      <trkpt lat="%s" lon="%s">`+"\n", formatFloat(point.Latitude), formatFloat(point.Longitude))
	if point.Altitude != nil {
		fmt.Fprintf(&buf, "        <ele>%s</ele>\n", formatFloat(*point.Altitude))
	}
	fmt.Fprintf(&buf, "        <time>%s</time>\n", time.Unix(point.Timestamp, 0).UTC().Format(time.RFC3339))
	if point.Speed != nil || point.Accuracy != nil {
		buf.WriteString("        <extensions>\n")
		if point.Speed != nil {
			fmt.Fprintf(&buf, "          <speed>%s</speed>\n", formatFloat(*point.Speed))
		}
		if point.Accuracy != nil {
			fmt.Fprintf(&buf, "          <accuracy>%s</accuracy>\n", formatFloat(*point.Accuracy))
		}
		buf.WriteString("        </extensions>\n")
	}
	buf.WriteString("      </trkpt>\n")
	if _, err := io.WriteString(this.writer, buf.String()); err != nil {
		return err
	}

	copied := *point
	this.lastPoint = &copied
	return nil
}

func (this *GpxStreamWriter) WriteFooter() error {
	if this.headerClosed {
		return nil
	}
	this.headerClosed = true
	var buf strings.Builder
	if this.startedSeg {
		buf.WriteString("    </trkseg>\n")
	}
	buf.WriteString("  </trk>\n</gpx>\n")
	_, err := io.WriteString(this.writer, buf.String())
	return err
}

type GeojsonStreamWriter struct {
	writer io.Writer
	count  int
	closed bool
}

func NewGeojsonStreamWriter(writer io.Writer) *GeojsonStreamWriter {
	return &GeojsonStreamWriter{writer: writer}
}

func (this *GeojsonStreamWriter) WriteHeader() error {
	_, err := io.WriteString(this.writer, `{"type":"FeatureCollection","features":[`)
	return err
}

func (this *GeojsonStreamWriter) WritePoint(point *model.Point) error {
	if point == nil {
		return nil
	}
	if this.count > 0 {
		if _, err := io.WriteString(this.writer, ","); err != nil {
			return err
		}
	}
	coords := []float64{point.Longitude, point.Latitude}
	if point.Altitude != nil {
		coords = append(coords, *point.Altitude)
	}
	props := map[string]any{
		"timestamp": point.Timestamp,
		"time":      time.Unix(point.Timestamp, 0).UTC().Format(time.RFC3339),
		"anomaly":   point.Anomaly,
	}
	if point.Speed != nil {
		props["speed"] = *point.Speed
	}
	if point.Altitude != nil {
		props["altitude"] = *point.Altitude
	}
	if point.Accuracy != nil {
		props["accuracy"] = *point.Accuracy
	}
	feature := map[string]any{
		"type": "Feature",
		"geometry": map[string]any{
			"type":        "Point",
			"coordinates": coords,
		},
		"properties": props,
	}
	data, err := json.Marshal(feature)
	if err != nil {
		return err
	}
	if _, err := this.writer.Write(data); err != nil {
		return err
	}
	this.count++
	return nil
}

func (this *GeojsonStreamWriter) WriteFooter() error {
	if this.closed {
		return nil
	}
	this.closed = true
	_, err := io.WriteString(this.writer, "]}\n")
	return err
}

func formatFloat(val float64) string {
	return strconv.FormatFloat(val, 'f', -1, 64)
}

type gpxDoc struct {
	Tracks []struct {
		Segments []struct {
			Points []gpxPoint `xml:"trkpt"`
		} `xml:"trkseg"`
	} `xml:"trk"`
	Waypoints []gpxPoint `xml:"wpt"`
	Routes    []struct {
		Points []gpxPoint `xml:"rtept"`
	} `xml:"rte"`
}

type gpxPoint struct {
	Lat        float64  `xml:"lat,attr"`
	Lon        float64  `xml:"lon,attr"`
	Ele        *float64 `xml:"ele"`
	Time       string   `xml:"time"`
	Extensions struct {
		Speed    *float64 `xml:"speed"`
		Accuracy *float64 `xml:"accuracy"`
	} `xml:"extensions"`
}

func ParseGpx(reader io.Reader) ([]model.PointInput, error) {
	var doc gpxDoc
	if err := xml.NewDecoder(reader).Decode(&doc); err != nil {
		return nil, errors.Errorf("解析 GPX 异常: %+v", err)
	}
	var result []model.PointInput
	appendPt := func(pt gpxPoint) {
		ts, ok := parseIsoTime(pt.Time)
		if !ok {
			return
		}
		result = append(result, model.PointInput{
			Timestamp: ts,
			Latitude:  pt.Lat,
			Longitude: pt.Lon,
			Altitude:  pt.Ele,
			Speed:     pt.Extensions.Speed,
			Accuracy:  pt.Extensions.Accuracy,
		})
	}
	for _, trk := range doc.Tracks {
		for _, seg := range trk.Segments {
			for _, pt := range seg.Points {
				appendPt(pt)
			}
		}
	}
	for _, rte := range doc.Routes {
		for _, pt := range rte.Points {
			appendPt(pt)
		}
	}
	for _, wpt := range doc.Waypoints {
		appendPt(wpt)
	}
	return result, nil
}

func ParseGeojson(reader io.Reader) ([]model.PointInput, error) {
	var doc struct {
		Type     string `json:"type"`
		Features []struct {
			Geometry struct {
				Type        string    `json:"type"`
				Coordinates []float64 `json:"coordinates"`
			} `json:"geometry"`
			Properties map[string]any `json:"properties"`
		} `json:"features"`
	}
	if err := json.NewDecoder(reader).Decode(&doc); err != nil {
		return nil, errors.Errorf("解析 GeoJSON 异常: %+v", err)
	}
	if doc.Type != "FeatureCollection" {
		return nil, errors.Errorf("解析 GeoJSON，类型不是 FeatureCollection")
	}
	result := make([]model.PointInput, 0, len(doc.Features))
	for _, feature := range doc.Features {
		if feature.Geometry.Type != "Point" || len(feature.Geometry.Coordinates) < 2 {
			continue
		}
		ts, ok := extractTimestampFromProps(feature.Properties)
		if !ok {
			continue
		}
		input := model.PointInput{
			Timestamp: ts,
			Longitude: feature.Geometry.Coordinates[0],
			Latitude:  feature.Geometry.Coordinates[1],
		}
		if len(feature.Geometry.Coordinates) >= 3 {
			alt := feature.Geometry.Coordinates[2]
			input.Altitude = &alt
		}
		if alt, ok := extractFloatProp(feature.Properties, "altitude"); ok {
			input.Altitude = &alt
		}
		if speed, ok := extractFloatProp(feature.Properties, "speed"); ok {
			input.Speed = &speed
		}
		if acc, ok := extractFloatProp(feature.Properties, "accuracy"); ok {
			input.Accuracy = &acc
		}
		result = append(result, input)
	}
	return result, nil
}

func parseIsoTime(raw string) (int64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return parsed.Unix(), true
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return parsed.Unix(), true
	}
	return 0, false
}

func extractTimestampFromProps(props map[string]any) (int64, bool) {
	if props == nil {
		return 0, false
	}
	for _, key := range []string{"timestamp", "time", "tst"} {
		raw, exists := props[key]
		if !exists || raw == nil {
			continue
		}
		switch val := raw.(type) {
		case float64:
			if math.IsNaN(val) || math.IsInf(val, 0) {
				continue
			}
			sec := int64(val)
			if sec > 10_000_000_000 {
				sec /= 1000
			}
			return sec, true
		case string:
			if num, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64); err == nil {
				if num > 10_000_000_000 {
					num /= 1000
				}
				return num, true
			}
			if ts, ok := parseIsoTime(val); ok {
				return ts, true
			}
		}
	}
	return 0, false
}

func extractFloatProp(props map[string]any, key string) (float64, bool) {
	if props == nil {
		return 0, false
	}
	raw, exists := props[key]
	if !exists || raw == nil {
		return 0, false
	}
	switch val := raw.(type) {
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return 0, false
		}
		return val, true
	case string:
		num, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
		if err != nil || math.IsNaN(num) || math.IsInf(num, 0) {
			return 0, false
		}
		return num, true
	}
	return 0, false
}
