package config

const (
	ListenAddress = ":7678"
	AuthCookieKey = "geokeep_token"
)

const (
	PathAuthLogin  = "/api/auth/login"
	PathAuthLogout = "/api/auth/logout"
	PathAuthMe     = "/api/auth/me"

	PathPointSelect   = "/api/points/select"
	PathPointMap      = "/api/points/map"
	PathPointCalendar = "/api/points/calendar"
	PathPointBatch    = "/api/points/batch"
	PathPointDelete   = "/api/points/delete"
	PathPointExport   = "/api/points/export"

	PathReportOwntracks = "/api/v1/owntracks/points"
	PathReportOverland  = "/api/v1/overland/batches"
	PathReportTraccar   = "/api/v1/traccar/points"
)
