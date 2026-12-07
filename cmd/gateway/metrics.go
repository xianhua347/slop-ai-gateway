package main

import (
	"net/http"
	"strconv"
	"time"
)

type summary struct {
	Calls, Tokens, Success, Hits int64
	Cost, Latency                float64
}
type bucket struct{ Time, Calls, Tokens int64 }

func (a *console) overview(w http.ResponseWriter, r *http.Request) {
	hours := 24
	if r.URL.Query().Get("range") == "7d" {
		hours = 168
	}
	now := time.Now().Unix()
	unit := int64(3600)
	if hours == 168 {
		unit *= 24
	}
	count := int64(hours) * 3600 / unit
	start := now/unit*unit - (count-1)*unit
	var totals summary
	err := a.db.QueryRow(`SELECT count(*),coalesce(sum(input+output),0),coalesce(sum(status='ok'),0),coalesce(sum(cached),0),coalesce(sum(cost),0),coalesce(avg(latency),0) FROM calls WHERE ts>=?`, start).Scan(&totals.Calls, &totals.Tokens, &totals.Success, &totals.Hits, &totals.Cost, &totals.Latency)
	if err != nil {
		fail(w, err)
		return
	}
	rows, err := a.db.Query("SELECT ts/?*?,count(*),sum(input+output) FROM calls WHERE ts>=? GROUP BY 1", unit, unit, start)
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	series := make([]bucket, count)
	for i := range series {
		series[i].Time = start + int64(i)*unit
	}
	for rows.Next() {
		var b bucket
		if err := rows.Scan(&b.Time, &b.Calls, &b.Tokens); err != nil {
			fail(w, err)
			return
		}
		i := (b.Time - start) / unit
		if i >= 0 && i < count {
			series[i] = b
		}
	}
	if err := rows.Err(); err != nil {
		fail(w, err)
		return
	}
	reply(w, map[string]any{"Totals": totals, "Series": series})
}

type callRow struct {
	ID, Time, Input, Output, Latency      int64
	Request, Tenant, Agent, Model, Status string
	Cost                                  float64
	Cached                                bool
}

func (a *console) logs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 || page > 1000000 {
		page = 1
	}
	search := "%" + q.Get("q") + "%"
	status := q.Get("status")
	where := " WHERE (model LIKE ? OR tenant LIKE ? OR request LIKE ? OR agent LIKE ?) AND (?='' OR status=?)"
	args := []any{search, search, search, search, status, status}
	var total int
	err := a.db.QueryRow("SELECT count(*) FROM calls"+where, args...).Scan(&total)
	if err != nil {
		fail(w, err)
		return
	}
	rows, err := a.db.Query("SELECT id,ts,request,tenant,agent,model,input,output,cost,latency,cached,status FROM calls"+where+" ORDER BY id DESC LIMIT 20 OFFSET ?", append(args, (page-1)*20)...)
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	items := []callRow{}
	for rows.Next() {
		var x callRow
		if err := rows.Scan(&x.ID, &x.Time, &x.Request, &x.Tenant, &x.Agent, &x.Model, &x.Input, &x.Output, &x.Cost, &x.Latency, &x.Cached, &x.Status); err != nil {
			fail(w, err)
			return
		}
		items = append(items, x)
	}
	if err = rows.Err(); err != nil {
		fail(w, err)
		return
	}
	reply(w, map[string]any{"Total": total, "Rows": items})
}
