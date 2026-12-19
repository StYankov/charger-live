package main

import (
	"bytes"
	"compress/zlib"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	_ "github.com/lib/pq"
)

//go:embed schema.sql
var schema string
var uuid = regexp.MustCompile("^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$")
var vin = regexp.MustCompile("^[A-HJ-NPR-Z0-9]{17}$")
var key = regexp.MustCompile("^[0-9A-F]{3}[.][A-Z0-9]{1,12}$")

type service struct{ db *sql.DB }
type handler func(*http.Request, string) (any, error)
type problem int

func (p problem) Error() string { return http.StatusText(int(p)) }

const bad problem = 400
const denied problem = 401
const conflict problem = 409

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func secret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func (s service) invite() (string, error) {
	code := secret()
	_, err := s.db.Exec("INSERT INTO invites VALUES($1,now()+interval '15 minutes')", digest([]byte(code)))
	return code, err
}

func (s service) routes() http.Handler {
	mux := http.NewServeMux()
	route := func(path string, f handler) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
			var id string
			if path != "POST /v1/enroll" {
				token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
				if !ok || len(token) != 64 || s.db.QueryRow("SELECT id FROM devices WHERE digest=$1 AND NOT revoked", digest([]byte(token))).Scan(&id) != nil {
					http.Error(w, "Unauthorized", 401)
					return
				}
			}
			if rid := r.PathValue("id"); rid != "" && !uuid.MatchString(rid) {
				http.Error(w, "Invalid ID", 400)
				return
			}
			result, err := f(r, id)
			if err != nil {
				code := 500
				if p, ok := err.(problem); ok {
					code = int(p)
				} else if errors.Is(err, sql.ErrNoRows) {
					code = 404
				} else {
					log.Printf("database request failed (%T)", err)
				}
				http.Error(w, http.StatusText(code), code)
				return
			}
			if data, ok := result.([]byte); ok {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Write(data)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(result)
		})
	}
	route("POST /v1/enroll", s.enroll)
	route("GET /v1/vehicles", s.vehicles)
	route("PUT /v1/vehicles/{id}", s.saveVehicle)
	route("GET /v1/status", s.status)
	route("PUT /v1/recordings/{id}", s.begin)
	route("PUT /v1/recordings/{id}/parts/{part}", s.upload)
	route("GET /v1/recordings/{id}/parts/{part}", s.download)
	route("POST /v1/recordings/{id}/commit", s.commit)
	return mux
}

func (s service) enroll(r *http.Request, _ string) (any, error) {
	var v struct{ Device, Code string }
	if json.NewDecoder(r.Body).Decode(&v) != nil || !uuid.MatchString(v.Device) || len(v.Code) != 64 {
		return nil, bad
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec("DELETE FROM invites WHERE digest=$1 AND expires>now()", digest([]byte(v.Code)))
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, denied
	}
	token := secret()
	_, err = tx.Exec("INSERT INTO devices(id,digest) VALUES($1,$2) ON CONFLICT(id) DO UPDATE SET digest=excluded.digest,revoked=false", v.Device, digest([]byte(token)))
	if err != nil {
		return nil, err
	}
	return map[string]string{"token": token}, tx.Commit()
}

func (s service) vehicles(_ *http.Request, _ string) (any, error) {
	rows, err := s.db.Query("SELECT body FROM vehicles ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []json.RawMessage{}
	for rows.Next() {
		var item json.RawMessage
		if err := rows.Scan(&item); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}
func (s service) saveVehicle(r *http.Request, _ string) (any, error) {
	body, err := io.ReadAll(r.Body)
	var v struct {
		ID, Name, Profile, VIN            string
		Version, Modified                 int64
		Manufacturer, Model, Year, Engine *string
	}
	if err != nil || len(body) > 4096 || json.Unmarshal(body, &v) != nil || v.ID != r.PathValue("id") || v.Version != 1 || v.Modified < 0 ||
		(v.Profile != "charger" && v.Profile != "generic") || strings.TrimSpace(v.Name) == "" || len(v.Name) > 120 || (v.VIN != "" && !vin.MatchString(v.VIN)) {
		return nil, bad
	}
	for _, f := range []*string{v.Manufacturer, v.Model, v.Year, v.Engine} {
		if f == nil || len(*f) > 120 {
			return nil, bad
		}
	}
	var fields map[string]any
	json.Unmarshal(body, &fields)
	for _, k := range []string{"id", "name", "manufacturer", "model", "year", "engine", "vin", "profile", "version", "modified"} {
		if fields[k] == nil {
			return nil, bad
		}
	}
	_, err = s.db.Exec(`INSERT INTO vehicles VALUES($1,$2) ON CONFLICT(id) DO UPDATE SET body=excluded.body
 WHERE (vehicles.body->>'modified')::bigint < $3`, v.ID, string(body), v.Modified)
	return true, err
}

type meta struct {
	GID      string `json:"gid"`
	Vehicle  string `json:"vehicle"`
	Device   string `json:"device"`
	Start    int64  `json:"start"`
	End      int64  `json:"end"`
	Count    int    `json:"count"`
	Imported int    `json:"imported"`
	Label    string `json:"label"`
	Reason   string `json:"reason"`
}

func (s service) begin(r *http.Request, device string) (any, error) {
	var m meta
	if json.NewDecoder(r.Body).Decode(&m) != nil || m.Device != device || m.GID != r.PathValue("id") || !uuid.MatchString(m.Vehicle) ||
		m.Start <= 0 || m.End < m.Start || m.Count < 0 || m.Imported < 0 || m.Imported > 1 || len(m.Label)+len(m.Reason) > 4096 {
		return nil, bad
	}
	b, _ := json.Marshal(m)
	_, err := s.db.Exec("INSERT INTO recordings(id,device,vehicle,meta) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING", m.GID, device, m.Vehicle, string(b))
	if err != nil {
		return nil, err
	}
	var same bool
	if err = s.db.QueryRow("SELECT meta=$2::jsonb FROM recordings WHERE id=$1", m.GID, string(b)).Scan(&same); err != nil {
		return nil, err
	}
	if !same {
		return nil, conflict
	}
	rows, err := s.db.Query("SELECT part,digest FROM parts WHERE recording=$1", m.GID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	known := map[string]string{}
	for rows.Next() {
		var n, h string
		if err = rows.Scan(&n, &h); err != nil {
			return nil, err
		}
		known[n] = h
	}
	return known, rows.Err()
}
func partNumber(r *http.Request) (int, error) {
	n, err := strconv.Atoi(r.PathValue("part"))
	if err != nil || n < 0 || n > 99999 {
		return 0, bad
	}
	return n, nil
}

type block struct {
	Table string
	Rows  []map[string]any
}

func validate(raw []byte) (string, error) {
	var b block
	if json.Unmarshal(raw, &b) != nil || len(b.Rows) == 0 || len(b.Rows) > 2048 {
		return "", bad
	}
	cols := map[string][]string{
		"raw": {"command", "response"}, "samples": {"key"}, "events": {"message"},
		"supported": {"ecu", "mode", "pid"}, "diagnostics": {"ecu", "kind", "name", "result"},
	}
	required, ok := cols[b.Table]
	if !ok {
		return "", bad
	}
	for _, row := range b.Rows {
		for _, col := range required {
			if _, ok := row[col].(string); !ok {
				return "", bad
			}
		}
		if b.Table != "supported" {
			x, ok := row["t"].(float64)
			if !ok || x <= 0 || x > 9999999999999 || float64(int64(x)) != x {
				return "", bad
			}
		}
		if b.Table == "samples" {
			if !key.MatchString(row["key"].(string)) {
				return "", bad
			}
		}
		if b.Table == "samples" || (b.Table == "diagnostics" && row["value"] != nil) {
			v, _ := row["value"].(string)
			n, err := strconv.ParseFloat(v, 64)
			if err != nil || math.IsInf(n, 0) || math.IsNaN(n) {
				return "", bad
			}
		}
	}
	return b.Table, nil
}
func (s service) upload(r *http.Request, device string) (any, error) {
	id := r.PathValue("id")
	part, err := partNumber(r)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, bad
	}
	z, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, bad
	}
	defer z.Close()
	raw, err := io.ReadAll(io.LimitReader(z, (2<<20)+1))
	h := digest(raw)
	if err != nil || len(raw) > 2<<20 || h != r.Header.Get("X-Digest") {
		return nil, bad
	}
	table, err := validate(raw)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var done bool
	if err = tx.QueryRow("SELECT revision IS NOT NULL FROM recordings WHERE id=$1 AND device=$2 FOR UPDATE", id, device).Scan(&done); err != nil {
		return nil, err
	}
	var old string
	err = tx.QueryRow("SELECT digest FROM parts WHERE recording=$1 AND part=$2", id, part).Scan(&old)
	if err == nil && old == h {
		return h, nil
	}
	if done || err == nil {
		return nil, conflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if _, err = tx.Exec("INSERT INTO parts VALUES($1,$2,$3,$4)", id, part, h, data); err != nil {
		return nil, err
	}
	if table == "samples" {
		_, err = tx.Exec(`INSERT INTO measurements SELECT $1,$2,n,(x->>'t')::bigint,x->>'key',(x->>'value')::float8
 FROM jsonb_array_elements($3::jsonb->'rows') WITH ORDINALITY AS a(x,n)`, id, part, string(raw))
		if err != nil {
			return nil, err
		}
	}
	return h, tx.Commit()
}
func (s service) commit(r *http.Request, device string) (any, error) {
	id := r.PathValue("id")
	var hashes []string
	if json.NewDecoder(r.Body).Decode(&hashes) != nil || len(hashes) == 0 {
		return nil, bad
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var count int
	var done bool
	err = tx.QueryRow("SELECT (meta->>'count')::int,revision IS NOT NULL FROM recordings WHERE id=$1 AND device=$2 FOR UPDATE", id, device).Scan(&count, &done)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query("SELECT part,digest FROM parts WHERE recording=$1 ORDER BY part", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	i := 0
	for rows.Next() {
		var n int
		var h string
		if err = rows.Scan(&n, &h); err != nil {
			return nil, err
		}
		if i >= len(hashes) || i != n || hashes[i] != h {
			return nil, conflict
		}
		i++
	}
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	var actual int
	if err = tx.QueryRow("SELECT count(*) FROM measurements WHERE recording=$1", id).Scan(&actual); err != nil {
		return nil, err
	}
	if count != actual || i != len(hashes) {
		return nil, conflict
	}
	if !done {
		// Serialize publication so the cursor cannot skip a late commit.
		if _, err = tx.Exec("SELECT pg_advisory_xact_lock(18765)"); err != nil {
			return nil, err
		}
		b, _ := json.Marshal(hashes)
		if _, err = tx.Exec("UPDATE recordings SET hashes=$1,revision=nextval('changes') WHERE id=$2", string(b), id); err != nil {
			return nil, err
		}
	}
	return hashes, tx.Commit()
}

func (s service) status(r *http.Request, _ string) (any, error) {
	after, err := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if err != nil || after < 0 {
		return nil, bad
	}
	rows, err := s.db.Query(`SELECT jsonb_build_object('meta',meta,'hashes',hashes,'revision',revision),count(*) OVER()
 FROM recordings WHERE revision>$1 ORDER BY revision LIMIT 20`, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []json.RawMessage{}
	total := 0
	for rows.Next() {
		var b json.RawMessage
		if err = rows.Scan(&b, &total); err != nil {
			return nil, err
		}
		items = append(items, b)
	}
	return map[string]any{"items": items, "total": total}, rows.Err()
}
func (s service) download(r *http.Request, _ string) (any, error) {
	n, err := partNumber(r)
	if err != nil {
		return nil, err
	}
	var payload []byte
	err = s.db.QueryRow(`SELECT payload FROM parts JOIN recordings ON recording=id WHERE id=$1 AND part=$2 AND revision IS NOT NULL`, r.PathValue("id"), n).Scan(&payload)
	return payload, err
}

func main() {
	db, err := sql.Open("postgres", os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(12)
	s := service{db}
	if len(os.Args) == 1 {
		addr := os.Getenv("LISTEN")
		if addr == "" {
			addr = "127.0.0.1:8080"
		}
		server := http.Server{Addr: addr, Handler: s.routes(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 45 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
		log.Fatal(server.ListenAndServe())
		return
	}
	switch os.Args[1] {
	case "migrate":
		_, err = db.Exec(schema)
	case "invite":
		var code string
		code, err = s.invite()
		if err == nil {
			fmt.Println(code)
		}
	case "revoke":
		if len(os.Args) != 3 || !uuid.MatchString(os.Args[2]) {
			log.Fatal("supply device UUID")
		}
		var result sql.Result
		result, err = db.Exec("UPDATE devices SET revoked=true WHERE id=$1", os.Args[2])
		if err == nil {
			n, _ := result.RowsAffected()
			fmt.Println(n, "device(s) revoked")
		}
	default:
		log.Fatal("expected migrate, invite or revoke")
	}
	if err != nil {
		log.Fatal(err)
	}
}
