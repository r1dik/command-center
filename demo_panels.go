package main

import "time"

// Made-up data for the demo and the tests.
func demoInternet(now time.Time) *Internet {
	v := &Internet{State: "ok", Says: "Working", Ping: 14.2, Jitter: 1.3, Name: "Example", Week: 2,
		Steps: []NetStep{{"Router", "ok", .5}, {"Modem", "ok", .9}, {"Example", "ok", 9.1}, {"Internet", "ok", 14.2}},
		Drops: []NetDrop{{now.Add(-26 * time.Hour).UnixMilli(), 48, "provider"}, {now.Add(-76 * time.Hour).UnixMilli(), 312, "modem"}, {now.Add(-9 * 24 * time.Hour).UnixMilli(), 21, "router"}}}
	for i := range netBars {
		b := [3]float64{13 + float64(i*7%5), 19 + float64(i*13%17), 0}
		switch i {
		case 31, 32:
			b = [3]float64{48, 121, 4}
		case 58:
			b = [3]float64{0, 0, 100}
		}
		if i < 6 {
			b = [3]float64{-1, -1, 0}
		}
		v.Bars = append(v.Bars, b)
	}
	return v
}

func demoMeals(now time.Time) *Meals {
	day := now.AddDate(0, 0, -int(now.Weekday()))
	return &Meals{WeekOf: day.Format(time.DateOnly), Note: "One all-day meal and two quick ones.", At: now.UnixMilli(), List: []Meal{
		{Title: "Slow Cooker Beef Stew", Prep: "20 min", Cook: "8–10 hr on Low", Serves: "6", Pot: true, Early: true},
		{Title: "Chicken Stir Fry", Prep: "10 min", Cook: "15 min", Serves: "4"},
		{Title: "Sheet Pan Sausage and Peppers", Prep: "10 min", Cook: "25 min", Serves: "4"}}}
}
