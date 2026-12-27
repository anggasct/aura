package schedule

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("LoadLocation(%q): %v", name, err)
	}
	return loc
}

func TestResolveWhen_FortyCaseENIDPartialDatesAndBounds(t *testing.T) {
	t.Parallel()
	jkt := mustLoc(t, "Asia/Jakarta")
	ber := mustLoc(t, "Europe/Berlin")
	nyc := mustLoc(t, "America/New_York")

	type tc struct {
		name      string
		tz        *time.Location
		now       time.Time
		dayTime   string
		in        When
		wantRing  bool
		wantErr   bool
		wantKind  string
		wantLocal string
		wantFire  time.Time
	}

	cases := []tc{
		{
			name:     "en_in_5_minutes_jakarta",
			tz:       jkt,
			now:      time.Date(2026, 12, 26, 7, 30, 15, 500000000, time.UTC),
			dayTime:  "08:00",
			in:       When{Kind: WhenOnce, InMinutes: 5},
			wantRing: true,
			wantKind: WhenOnce,
			wantFire: time.Date(2026, 12, 26, 7, 35, 15, 0, time.UTC),
		},
		{
			name:     "id_dalam_15_menit_jakarta",
			tz:       jkt,
			now:      time.Date(2026, 12, 26, 7, 30, 0, 0, time.UTC),
			dayTime:  "08:00",
			in:       When{Kind: WhenOnce, InMinutes: 15},
			wantRing: true,
			wantKind: WhenOnce,
			wantFire: time.Date(2026, 12, 26, 7, 45, 0, 0, time.UTC),
		},
		{
			name:     "in_1_year_boundary_allowed",
			tz:       jkt,
			now:      time.Date(2026, 12, 26, 7, 30, 0, 0, time.UTC),
			dayTime:  "08:00",
			in:       When{Kind: WhenOnce, InMinutes: 525600},
			wantRing: true,
			wantKind: WhenOnce,
			wantFire: time.Date(2026, 12, 26, 7, 30, 0, 0, time.UTC).Add(525600 * time.Minute),
		},
		{
			name:    "in_minutes_above_1_year_rejected",
			tz:      jkt,
			now:     time.Date(2026, 12, 26, 7, 30, 0, 0, time.UTC),
			dayTime: "08:00",
			in:      When{Kind: WhenOnce, InMinutes: 525601},
			wantErr: true,
		},
		{
			name:    "in_minutes_negative_rejected",
			tz:      jkt,
			now:     time.Date(2026, 12, 26, 7, 30, 0, 0, time.UTC),
			dayTime: "08:00",
			in:      When{Kind: WhenOnce, InMinutes: -5},
			wantErr: true,
		},
		{
			name:    "in_minutes_and_date_mutually_exclusive",
			tz:      jkt,
			now:     time.Date(2026, 12, 26, 7, 30, 0, 0, time.UTC),
			dayTime: "08:00",
			in:      When{Kind: WhenOnce, InMinutes: 10, Date: "2026-12-27", Time: "09:00"},
			wantErr: true,
		},
		{
			name:      "explicit_date_time_jakarta",
			tz:        jkt,
			now:       time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, Date: "2027-01-05", Time: "08:00"},
			wantRing:  true,
			wantKind:  WhenOnce,
			wantLocal: "2027-01-05 08:00",
		},
		{
			name:      "explicit_date_5_years_ahead_allowed",
			tz:        jkt,
			now:       time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, Date: "2031-12-25", Time: "09:00"},
			wantRing:  true,
			wantKind:  WhenOnce,
			wantLocal: "2031-12-25 09:00",
		},
		{
			name:    "explicit_date_beyond_5_years_rejected",
			tz:      jkt,
			now:     time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime: "08:00",
			in:      When{Kind: WhenOnce, Date: "2032-01-10", Time: "09:00"},
			wantErr: true,
		},
		{
			name:    "explicit_date_in_past_rejected",
			tz:      jkt,
			now:     time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime: "08:00",
			in:      When{Kind: WhenOnce, Date: "2026-12-25", Time: "09:00"},
			wantErr: true,
		},
		{
			name:      "en_on_the_5th_from_dec_26_rolls_to_jan_5",
			tz:        jkt,
			now:       time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, DayOfMonth: 5, DayOnly: true},
			wantRing:  false,
			wantKind:  WhenOnce,
			wantLocal: "2027-01-05 08:00",
		},
		{
			name:      "id_tanggal_28_from_dec_26_stays_dec_28",
			tz:        jkt,
			now:       time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, DayOfMonth: 28, Time: "09:30"},
			wantRing:  true,
			wantKind:  WhenOnce,
			wantLocal: "2026-12-28 09:30",
		},
		{
			name:      "feb_29_resolves_to_next_leap_year_2028",
			tz:        jkt,
			now:       time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, DayOfMonth: 29, Month: 2, Time: "09:00"},
			wantRing:  true,
			wantKind:  WhenOnce,
			wantLocal: "2028-02-29 09:00",
		},
		{
			name:      "feb_29_from_mar_2028_resolves_to_2032",
			tz:        ber,
			now:       time.Date(2028, 3, 1, 10, 0, 0, 0, ber),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, DayOfMonth: 29, Month: 2, Time: "10:00"},
			wantRing:  true,
			wantKind:  WhenOnce,
			wantLocal: "2032-02-29 10:00",
		},
		{
			name:    "april_31_invalid_short_month_rejected",
			tz:      jkt,
			now:     time.Date(2026, 4, 10, 10, 0, 0, 0, jkt),
			dayTime: "08:00",
			in:      When{Kind: WhenOnce, DayOfMonth: 31, Month: 4, Time: "09:00"},
			wantErr: true,
		},
		{
			name:    "feb_30_invalid_rejected",
			tz:      nyc,
			now:     time.Date(2026, 1, 10, 10, 0, 0, 0, nyc),
			dayTime: "08:00",
			in:      When{Kind: WhenOnce, DayOfMonth: 30, Month: 2, Time: "09:00"},
			wantErr: true,
		},
		{
			name:      "day_31_no_month_in_april_skips_to_may_31",
			tz:        jkt,
			now:       time.Date(2026, 4, 10, 10, 0, 0, 0, jkt),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, DayOfMonth: 31, Time: "09:00"},
			wantRing:  true,
			wantKind:  WhenOnce,
			wantLocal: "2026-05-31 09:00",
		},
		{
			name:      "day_31_no_month_in_feb_skips_to_mar_31",
			tz:        nyc,
			now:       time.Date(2026, 2, 10, 10, 0, 0, 0, nyc),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, DayOfMonth: 31, Time: "09:00"},
			wantRing:  true,
			wantKind:  WhenOnce,
			wantLocal: "2026-03-31 09:00",
		},
		{
			name:      "at_5_ambiguous_at_10am_resolves_to_17_00_today",
			tz:        jkt,
			now:       time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, Hour12Ambiguous: 5},
			wantRing:  true,
			wantKind:  WhenOnce,
			wantLocal: "2026-12-26 17:00",
		},
		{
			name:      "at_5_ambiguous_at_18_00_rolls_to_tomorrow_17_00",
			tz:        jkt,
			now:       time.Date(2026, 12, 26, 18, 0, 0, 0, jkt),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, Hour12Ambiguous: 5},
			wantRing:  true,
			wantKind:  WhenOnce,
			wantLocal: "2026-12-27 17:00",
		},
		{
			name:      "at_9_ambiguous_at_07_30_resolves_to_09_00_today",
			tz:        ber,
			now:       time.Date(2026, 12, 26, 7, 30, 0, 0, ber),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, Hour12Ambiguous: 9},
			wantRing:  true,
			wantKind:  WhenOnce,
			wantLocal: "2026-12-26 09:00",
		},
		{
			name:      "at_9_ambiguous_at_10_00_resolves_to_21_00_today",
			tz:        ber,
			now:       time.Date(2026, 12, 26, 10, 0, 0, 0, ber),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, Hour12Ambiguous: 9},
			wantRing:  true,
			wantKind:  WhenOnce,
			wantLocal: "2026-12-26 21:00",
		},
		{
			name:      "explicit_24h_05_00_taken_verbatim",
			tz:        nyc,
			now:       time.Date(2026, 12, 26, 10, 0, 0, 0, nyc),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, Date: "2026-12-27", Time: "05:00"},
			wantRing:  true,
			wantKind:  WhenOnce,
			wantLocal: "2026-12-27 05:00",
		},
		{
			name:      "day_only_tomorrow_uses_day_reminder_time_ring_false",
			tz:        jkt,
			now:       time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, Date: "2026-12-27", DayOnly: true},
			wantRing:  false,
			wantKind:  WhenOnce,
			wantLocal: "2026-12-27 08:00",
		},
		{
			name:      "day_only_custom_day_reminder_time_09_15",
			tz:        jkt,
			now:       time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime:   "09:15",
			in:        When{Kind: WhenOnce, Date: "2026-12-27", DayOnly: true},
			wantRing:  false,
			wantKind:  WhenOnce,
			wantLocal: "2026-12-27 09:15",
		},
		{
			name:      "day_only_today_before_08_00_uses_08_00",
			tz:        jkt,
			now:       time.Date(2026, 12, 26, 6, 30, 0, 0, jkt),
			dayTime:   "08:00",
			in:        When{Kind: WhenOnce, Date: "2026-12-26", DayOnly: true},
			wantRing:  false,
			wantKind:  WhenOnce,
			wantLocal: "2026-12-26 08:00",
		},
		{
			name:     "day_only_today_after_08_00_uses_plus_1h_ring_false",
			tz:       jkt,
			now:      time.Date(2026, 12, 26, 10, 15, 22, 999, jkt),
			dayTime:  "08:00",
			in:       When{Kind: WhenOnce, Date: "2026-12-26", DayOnly: true},
			wantRing: false,
			wantKind: WhenOnce,
			wantFire: time.Date(2026, 12, 26, 11, 15, 22, 0, jkt).UTC(),
		},
		{
			name:     "daily_single_time",
			tz:       jkt,
			now:      time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime:  "08:00",
			in:       When{Kind: WhenDaily, Times: []string{"07:00"}},
			wantRing: true,
			wantKind: WhenDaily,
		},
		{
			name:     "daily_three_times_medicine",
			tz:       jkt,
			now:      time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime:  "08:00",
			in:       When{Kind: WhenDaily, Times: []string{"20:00", "08:00", "13:00"}},
			wantRing: true,
			wantKind: WhenDaily,
		},
		{
			name:    "daily_times_closer_than_15m_rejected",
			tz:      jkt,
			now:     time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime: "08:00",
			in:      When{Kind: WhenDaily, Times: []string{"08:00", "08:10"}},
			wantErr: true,
		},
		{
			name:    "daily_over_12_times_rejected",
			tz:      jkt,
			now:     time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime: "08:00",
			in:      When{Kind: WhenDaily, Times: []string{"01:00", "02:00", "03:00", "04:00", "05:00", "06:00", "07:00", "08:00", "09:00", "10:00", "11:00", "12:00", "13:00"}},
			wantErr: true,
		},
		{
			name:     "weekly_mon_wed_fri_berlin",
			tz:       ber,
			now:      time.Date(2026, 12, 26, 10, 0, 0, 0, ber),
			dayTime:  "08:00",
			in:       When{Kind: WhenWeekly, Days: []string{"mon", "wed", "fri"}, Times: []string{"09:00"}},
			wantRing: true,
			wantKind: WhenWeekly,
		},
		{
			name:    "weekly_invalid_day_rejected",
			tz:      ber,
			now:     time.Date(2026, 12, 26, 10, 0, 0, 0, ber),
			dayTime: "08:00",
			in:      When{Kind: WhenWeekly, Days: []string{"funday"}, Times: []string{"09:00"}},
			wantErr: true,
		},
		{
			name:     "monthly_15th_new_york",
			tz:       nyc,
			now:      time.Date(2026, 12, 26, 10, 0, 0, 0, nyc),
			dayTime:  "08:00",
			in:       When{Kind: WhenMonthly, Day: "15", Times: []string{"09:00"}},
			wantRing: true,
			wantKind: WhenMonthly,
		},
		{
			name:     "monthly_last_day_jakarta",
			tz:       jkt,
			now:      time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime:  "08:00",
			in:       When{Kind: WhenMonthly, Day: "last", Times: []string{"17:00"}},
			wantRing: true,
			wantKind: WhenMonthly,
		},
		{
			name:    "monthly_day_32_rejected",
			tz:      jkt,
			now:     time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime: "08:00",
			in:      When{Kind: WhenMonthly, Day: "32", Times: []string{"09:00"}},
			wantErr: true,
		},
		{
			name:     "interval_every_60m_daytime_window",
			tz:       jkt,
			now:      time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime:  "08:00",
			in:       When{Kind: WhenInterval, EveryMinutes: 60, From: "08:00", To: "18:00", Days: []string{"mon", "tue", "wed", "thu", "fri"}},
			wantRing: true,
			wantKind: WhenInterval,
		},
		{
			name:     "interval_overnight_22_00_to_06_00_mon_fri",
			tz:       nyc,
			now:      time.Date(2026, 12, 26, 10, 0, 0, 0, nyc),
			dayTime:  "08:00",
			in:       When{Kind: WhenInterval, EveryMinutes: 60, From: "22:00", To: "06:00", Days: []string{"mon", "tue", "wed", "thu", "fri"}},
			wantRing: true,
			wantKind: WhenInterval,
		},
		{
			name:    "interval_below_15m_rejected",
			tz:      jkt,
			now:     time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime: "08:00",
			in:      When{Kind: WhenInterval, EveryMinutes: 10},
			wantErr: true,
		},
		{
			name:    "interval_above_720m_rejected",
			tz:      jkt,
			now:     time.Date(2026, 12, 26, 10, 0, 0, 0, jkt),
			dayTime: "08:00",
			in:      When{Kind: WhenInterval, EveryMinutes: 800},
			wantErr: true,
		},
	}

	if len(cases) < 40 {
		t.Fatalf("expected at least 40 test cases, got %d", len(cases))
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, ring, err := ResolveWhen(&c.in, c.tz, c.now, c.dayTime)
			if c.wantErr {
				if err == nil {
					t.Fatalf("ResolveWhen(%+v) succeeded with %+v, want error", c.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveWhen(%+v) failed: %v", c.in, err)
			}
			if got.Kind != c.wantKind {
				t.Errorf("Kind = %q, want %q", got.Kind, c.wantKind)
			}
			if ring != c.wantRing {
				t.Errorf("ring = %v, want %v", ring, c.wantRing)
			}
			if c.wantLocal != "" {
				inst, oErr := OnceInstant(&got, c.tz)
				if oErr != nil {
					t.Fatalf("OnceInstant: %v", oErr)
				}
				if gotLocal := inst.In(c.tz).Format("2006-01-02 15:04"); gotLocal != c.wantLocal {
					t.Errorf("local fire = %q, want %q", gotLocal, c.wantLocal)
				}
			}
			if !c.wantFire.IsZero() {
				inst, oErr := OnceInstant(&got, c.tz)
				if oErr != nil {
					t.Fatalf("OnceInstant: %v", oErr)
				}
				if !inst.Equal(c.wantFire) {
					t.Errorf("fire UTC = %s, want %s", inst.Format(time.RFC3339Nano), c.wantFire.Format(time.RFC3339Nano))
				}
				if inst.Nanosecond() != 0 {
					t.Errorf("fire nanoseconds = %d, want 0", inst.Nanosecond())
				}
			}
		})
	}
}

func TestNextFireWhen_DSTTransitionsAndOvernightIntervals(t *testing.T) {
	t.Parallel()
	ber := mustLoc(t, "Europe/Berlin")
	nyc := mustLoc(t, "America/New_York")

	t.Run("berlin_spring_forward_collision_deduped", func(t *testing.T) {
		t.Parallel()
		w := &When{Kind: WhenDaily, Times: []string{"02:15", "02:45"}}
		after := time.Date(2026, 3, 28, 23, 0, 0, 0, ber)
		first, err := NextFireWhen(w, ber, after)
		if err != nil {
			t.Fatalf("first fire: %v", err)
		}
		if got := first.In(ber).Format("2006-01-02 15:04"); got != "2026-03-29 03:00" {
			t.Errorf("spring-forward fire = %s, want 2026-03-29 03:00", first.In(ber).Format(time.RFC3339))
		}
		second, err := NextFireWhen(w, ber, first)
		if err != nil {
			t.Fatalf("second fire: %v", err)
		}
		if got := second.In(ber).Format("2006-01-02 15:04"); got != "2026-03-30 02:15" {
			t.Errorf("after deduped spring-forward fire, next = %s, want 2026-03-30 02:15", got)
		}
	})

	t.Run("berlin_fall_back_single_fire", func(t *testing.T) {
		t.Parallel()
		w := &When{Kind: WhenDaily, Times: []string{"02:30"}}
		after := time.Date(2026, 10, 24, 23, 0, 0, 0, ber)
		first, err := NextFireWhen(w, ber, after)
		if err != nil {
			t.Fatalf("first fire: %v", err)
		}
		if first.In(ber).Day() != 25 || first.In(ber).Hour() != 2 || first.In(ber).Minute() != 30 {
			t.Errorf("fall-back first fire = %s, want Oct 25 02:30", first.In(ber).Format(time.RFC3339))
		}
		second, err := NextFireWhen(w, ber, first)
		if err != nil {
			t.Fatalf("second fire: %v", err)
		}
		if second.In(ber).Day() != 26 {
			t.Errorf("fall-back fired twice on Oct 25: second = %s", second.In(ber).Format(time.RFC3339))
		}
	})

	t.Run("overnight_interval_22_00_to_06_00_mon_fri", func(t *testing.T) {
		t.Parallel()
		w := &When{Kind: WhenInterval, EveryMinutes: 120, From: "22:00", To: "06:00", Days: []string{"mon", "tue", "wed", "thu", "fri"}}
		cursor := time.Date(2026, 12, 28, 21, 0, 0, 0, nyc)
		var fires []time.Time
		for range 6 {
			next, err := NextFireWhen(w, nyc, cursor)
			if err != nil {
				t.Fatalf("NextFireWhen: %v", err)
			}
			fires = append(fires, next.In(nyc))
			cursor = next
		}
		wantHours := []int{22, 0, 2, 4, 6, 22}
		for i, wantH := range wantHours {
			if fires[i].Hour() != wantH {
				t.Errorf("fire[%d] = %s, want hour %02d", i, fires[i].Format(time.RFC3339), wantH)
			}
		}
	})

	t.Run("monthly_last_across_short_and_leap_months", func(t *testing.T) {
		t.Parallel()
		w := &When{Kind: WhenMonthly, Day: "last", Times: []string{"09:00"}}
		cursor := time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)
		wantDays := []string{"2028-01-31", "2028-02-29", "2028-03-31", "2028-04-30"}
		for i, wantDay := range wantDays {
			next, err := NextFireWhen(w, time.UTC, cursor)
			if err != nil {
				t.Fatalf("step %d: %v", i, err)
			}
			if got := next.Format("2006-01-02"); got != wantDay {
				t.Errorf("step %d = %s, want %s", i, got, wantDay)
			}
			cursor = next
		}
	})

	t.Run("once_returns_ErrNoNextFire_after_instant", func(t *testing.T) {
		t.Parallel()
		fire := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		w := &When{Kind: WhenOnce, FireAtUTC: fire.Format(time.RFC3339)}
		got, err := NextFireWhen(w, time.UTC, fire.Add(-time.Minute))
		if err != nil || !got.Equal(fire) {
			t.Fatalf("before fire: got (%s, %v), want %s", got, err, fire)
		}
		_, err = NextFireWhen(w, time.UTC, fire)
		if !errors.Is(err, ErrNoNextFire) {
			t.Fatalf("at fire: err = %v, want ErrNoNextFire", err)
		}
	})
}

func TestFormatHelpersZeroJargon(t *testing.T) {
	t.Parallel()
	jkt := mustLoc(t, "Asia/Jakarta")
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, jkt)
	samples := []string{
		FormatWhen(&When{Kind: WhenDaily, Times: []string{"08:00", "13:00", "20:00"}}, jkt, now),
		FormatWhen(&When{Kind: WhenWeekly, Days: []string{"mon", "fri"}, Times: []string{"09:00"}}, jkt, now),
		FormatWhen(&When{Kind: WhenMonthly, Day: "last", Times: []string{"17:00"}}, jkt, now),
		FormatWhen(&When{Kind: WhenInterval, EveryMinutes: 60, From: "08:00", To: "18:00"}, jkt, now),
		FormatReminderLine(&When{Kind: WhenOnce, FireAtUTC: now.Add(5 * time.Minute).UTC().Format(time.RFC3339)}, jkt, now),
		FormatFailureReason(string(ErrorCodeCostLimitReached)),
		FormatFailureReason("model_down"),
		FormatFailureReason("approval_denied"),
	}
	forbidden := []string{"cron", "webhook", "workflow", "trigger", "Asia/Jakarta"}
	for _, s := range samples {
		if strings.TrimSpace(s) == "" {
			t.Errorf("empty formatted sample")
		}
		low := strings.ToLower(s)
		for _, bad := range forbidden {
			if strings.Contains(low, strings.ToLower(bad)) {
				t.Errorf("formatted text %q contains forbidden jargon %q", s, bad)
			}
		}
	}
}
