package runtime

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/yosuang/philo/server/internal/domain"
)

type cronSpec struct {
	minutes  [60]bool
	hours    [24]bool
	dom      [32]bool
	months   [13]bool
	dow      [7]bool
	domWild  bool
	dowWild  bool
}

func ValidateCronExpr(expr string) error {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "@every ") {
		durStr := strings.TrimSpace(strings.TrimPrefix(trimmed, "@every "))
		dur, err := time.ParseDuration(durStr)
		if err != nil || dur < time.Millisecond {
			return fmt.Errorf("%w: invalid @every duration %q", domain.ErrInvalidInput, expr)
		}
		return nil
	}
	_, err := parseCronSpec(trimmed)
	return err
}

func ComputeNextFire(expr string, ref time.Time) (time.Time, bool, error) {
	if ref.IsZero() {
		ref = time.Now().UTC()
	} else {
		ref = ref.UTC()
	}
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return ref, false, nil
	}
	if strings.HasPrefix(trimmed, "@every ") {
		durStr := strings.TrimSpace(strings.TrimPrefix(trimmed, "@every "))
		dur, err := time.ParseDuration(durStr)
		if err != nil || dur < time.Millisecond {
			return time.Time{}, false, fmt.Errorf("%w: invalid @every duration %q", domain.ErrInvalidInput, expr)
		}
		return ref.Add(dur), true, nil
	}
	spec, err := parseCronSpec(trimmed)
	if err != nil {
		return time.Time{}, false, err
	}
	t := ref.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for !t.After(limit) {
		if !spec.months[int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if !spec.matchesDay(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if !spec.hours[t.Hour()] {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, time.UTC)
			continue
		}
		if !spec.minutes[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		return t, true, nil
	}
	return time.Time{}, false, fmt.Errorf("%w: cron expression %q has no occurrence within 5 years", domain.ErrInvalidInput, expr)
}

func (s cronSpec) matchesDay(t time.Time) bool {
	domMatch := s.dom[t.Day()]
	dowMatch := s.dow[int(t.Weekday())]
	if !s.domWild && !s.dowWild {
		return domMatch || dowMatch
	}
	return domMatch && dowMatch
}

func parseCronSpec(expr string) (cronSpec, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return cronSpec{}, fmt.Errorf("%w: cron expression must have 5 fields", domain.ErrInvalidInput)
	}
	var spec cronSpec
	if err := parseCronField(fields[0], 0, 59, spec.minutes[:], false); err != nil {
		return cronSpec{}, err
	}
	if err := parseCronField(fields[1], 0, 23, spec.hours[:], false); err != nil {
		return cronSpec{}, err
	}
	spec.domWild = fields[2] == "*"
	if err := parseCronField(fields[2], 1, 31, spec.dom[:], false); err != nil {
		return cronSpec{}, err
	}
	if err := parseCronField(fields[3], 1, 12, spec.months[:], false); err != nil {
		return cronSpec{}, err
	}
	spec.dowWild = fields[4] == "*"
	var dowRaw [8]bool
	if err := parseCronField(fields[4], 0, 7, dowRaw[:], true); err != nil {
		return cronSpec{}, err
	}
	for i := 0; i < 7; i++ {
		spec.dow[i] = dowRaw[i]
	}
	if dowRaw[7] {
		spec.dow[0] = true
	}
	return spec, nil
}

func parseCronField(raw string, minVal, maxVal int, out []bool, allowSeven bool) error {
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return fmt.Errorf("%w: empty cron field segment", domain.ErrInvalidInput)
		}
		step := 1
		rangeStr := part
		if slash := strings.IndexByte(part, '/'); slash >= 0 {
			rangeStr = part[:slash]
			stepStr := part[slash+1:]
			parsedStep, err := strconv.Atoi(stepStr)
			if err != nil || parsedStep <= 0 {
				return fmt.Errorf("%w: invalid cron step %q", domain.ErrInvalidInput, part)
			}
			step = parsedStep
		}
		var lo, hi int
		if rangeStr == "*" {
			lo = minVal
			hi = maxVal
			if allowSeven {
				hi = 6
			}
		} else if dash := strings.IndexByte(rangeStr, '-'); dash >= 0 {
			var err1, err2 error
			lo, err1 = strconv.Atoi(rangeStr[:dash])
			hi, err2 = strconv.Atoi(rangeStr[dash+1:])
			if err1 != nil || err2 != nil || lo < minVal || hi > maxVal || lo > hi {
				return fmt.Errorf("%w: invalid cron range %q", domain.ErrInvalidInput, part)
			}
		} else {
			v, err := strconv.Atoi(rangeStr)
			if err != nil || v < minVal || v > maxVal {
				return fmt.Errorf("%w: invalid cron value %q", domain.ErrInvalidInput, part)
			}
			lo = v
			if strings.ContainsRune(part, '/') {
				hi = maxVal
				if allowSeven && lo < 7 {
					hi = 6
				}
			} else {
				hi = v
			}
		}
		for v := lo; v <= hi; v += step {
			out[v] = true
		}
	}
	return nil
}
