package runner

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

func cronMatch(expr string, t time.Time) (bool, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return false, fmt.Errorf("expected five cron fields")
	}
	values := []int{t.Minute(), t.Hour(), t.Day(), int(t.Month()), int(t.Weekday())}
	limits := [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	for i, part := range fields {
		hit, err := cronField(part, values[i], limits[i][0], limits[i][1])
		if err != nil {
			return false, err
		}
		if !hit {
			return false, nil
		}
	}
	return true, nil
}
func cronField(expr string, value, low, high int) (bool, error) {
	for _, part := range strings.Split(expr, ",") {
		step := 1
		if strings.Contains(part, "/") {
			pieces := strings.SplitN(part, "/", 2)
			part = pieces[0]
			n, err := strconv.Atoi(pieces[1])
			if err != nil || n < 1 {
				return false, fmt.Errorf("invalid cron step")
			}
			step = n
		}
		min, max := low, high
		if part != "*" {
			if strings.Contains(part, "-") {
				pair := strings.SplitN(part, "-", 2)
				a, e1 := strconv.Atoi(pair[0])
				b, e2 := strconv.Atoi(pair[1])
				if e1 != nil || e2 != nil {
					return false, fmt.Errorf("invalid cron range")
				}
				min, max = a, b
			} else {
				n, err := strconv.Atoi(part)
				if err != nil {
					return false, fmt.Errorf("invalid cron field")
				}
				min, max = n, n
			}
		}
		if min < low || max > high || min > max {
			return false, fmt.Errorf("cron field out of range")
		}
		if value >= min && value <= max && (value-min)%step == 0 {
			return true, nil
		}
		if high == 7 && max == 7 && value == 0 && min <= 7 && (7-min)%step == 0 {
			return true, nil
		}
	}
	return false, nil
}
