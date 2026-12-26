package smarthome

import (
	"math"
	"strings"
	"time"
)

func ComputeSolarTime(date time.Time, latDeg, lonDeg float64, loc *time.Location, event string) (time.Time, bool) {
	if math.IsNaN(latDeg) || math.IsInf(latDeg, 0) || math.IsNaN(lonDeg) || math.IsInf(lonDeg, 0) {
		return time.Time{}, false
	}
	if latDeg < -90 || latDeg > 90 || lonDeg < -180 || lonDeg > 180 {
		return time.Time{}, false
	}
	if loc == nil {
		loc = time.UTC
	}
	ev := strings.ToLower(strings.TrimSpace(event))
	isSunrise := ev == "sunrise"
	isSunset := ev == "sunset"
	if !isSunrise && !isSunset {
		return time.Time{}, false
	}

	localDate := date.In(loc)
	y, m, d := localDate.Date()
	noonUTC := time.Date(y, m, d, 12, 0, 0, 0, time.UTC)
	jd := julianDay(noonUTC)
	t := (jd - 2451545.0) / 36525.0

	geomMeanLongSun := math.Mod(280.46646+t*(36000.76983+t*0.0003032), 360.0)
	if geomMeanLongSun < 0 {
		geomMeanLongSun += 360.0
	}
	geomMeanAnomSun := 357.52911 + t*(35999.05029-0.0001537*t)
	eccentEarthOrbit := 0.016708634 - t*(0.000042037+0.0000001267*t)

	anomRad := degToRad(geomMeanAnomSun)
	sunEqOfCtr := math.Sin(anomRad)*(1.914602-t*(0.004817+0.000014*t)) +
		math.Sin(2*anomRad)*(0.019993-0.000101*t) +
		math.Sin(3*anomRad)*0.000289
	sunTrueLong := geomMeanLongSun + sunEqOfCtr
	sunAppLong := sunTrueLong - 0.00569 - 0.00478*math.Sin(degToRad(125.04-1934.136*t))

	meanObliqEcliptic := 23.0 + (26.0+(21.448-t*(46.815+t*(0.00059-t*0.001813)))/60.0)/60.0
	obliqCorr := meanObliqEcliptic + 0.00256*math.Cos(degToRad(125.04-1934.136*t))

	sunDeclinRad := math.Asin(math.Sin(degToRad(obliqCorr)) * math.Sin(degToRad(sunAppLong)))

	varY := math.Tan(degToRad(obliqCorr / 2.0))
	varY *= varY
	longRad := degToRad(geomMeanLongSun)
	eqOfTime := 4.0 * radToDeg(
		varY*math.Sin(2*longRad)-
			2*eccentEarthOrbit*math.Sin(anomRad)+
			4*eccentEarthOrbit*varY*math.Sin(anomRad)*math.Cos(2*longRad)-
			0.5*varY*varY*math.Sin(4*longRad)-
			1.25*eccentEarthOrbit*eccentEarthOrbit*math.Sin(2*anomRad),
	)

	latRad := degToRad(latDeg)
	cosHA := math.Cos(degToRad(90.833))/(math.Cos(latRad)*math.Cos(sunDeclinRad)) - math.Tan(latRad)*math.Tan(sunDeclinRad)
	if cosHA < -1.0 || cosHA > 1.0 {
		return time.Time{}, false
	}
	haDeg := radToDeg(math.Acos(cosHA))

	solarNoonMinUTC := 720.0 - 4.0*lonDeg - eqOfTime
	var eventMinUTC float64
	if isSunrise {
		eventMinUTC = solarNoonMinUTC - 4.0*haDeg
	} else {
		eventMinUTC = solarNoonMinUTC + 4.0*haDeg
	}

	dayStartUTC := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	eventTime := dayStartUTC.Add(time.Duration(math.Round(eventMinUTC * float64(time.Minute))))
	return eventTime.In(loc), true
}

func julianDay(t time.Time) float64 {
	return float64(t.UTC().Unix())/86400.0 + 2440587.5
}

func degToRad(d float64) float64 { return d * math.Pi / 180.0 }
func radToDeg(r float64) float64 { return r * 180.0 / math.Pi }
