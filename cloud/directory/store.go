package directory

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"
)

type account struct {
	Card    Card
	Seq     uint64
	Blocked []string
}
type database struct {
	Devices  map[string]account
	Requests map[string]Item
}
type Store struct {
	mu          sync.Mutex
	db          database
	path        string
	now         func() time.Time
	nextCleanup time.Time
}

func New(path string) (*Store, error) {
	s := &Store{path: path, now: time.Now, db: database{map[string]account{}, map[string]Item{}}}
	if path != "" {
		raw, e := os.ReadFile(path)
		if e != nil && !os.IsNotExist(e) {
			return nil, e
		}
		if e == nil {
			if json.Unmarshal(raw, &s.db) != nil || s.db.Devices == nil || s.db.Requests == nil {
				return nil, errors.New("invalid device directory")
			}
		} else if e = s.commit(s.db); e != nil {
			return nil, e
		}
	}
	return s, nil
}
func (s *Store) commit(next database) error {
	if s.path != "" {
		dir := filepath.Dir(s.path)
		f, e := os.CreateTemp(dir, ".directory-*")
		if e != nil {
			return e
		}
		defer os.Remove(f.Name())
		e = json.NewEncoder(f).Encode(next)
		if e == nil {
			e = f.Sync()
		}
		if closeErr := f.Close(); e == nil {
			e = closeErr
		}
		if e != nil {
			return e
		}
		if e = os.Rename(f.Name(), s.path); e != nil {
			return e
		}
		if d, e := os.Open(dir); e == nil {
			_ = d.Sync()
			_ = d.Close()
		}
	}
	s.db = next
	return nil
}

func (s *Store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost || r.URL.RawQuery != "" {
		w.WriteHeader(405)
		return
	}
	var q Command
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || !q.Valid() {
		w.WriteHeader(400)
		return
	}
	v := s.execute(q)
	if v.Error != "" {
		w.WriteHeader(409)
	}
	_ = json.NewEncoder(w).Encode(v)
}
func fail(msg string) Response { return Response{Error: msg} }
func (s *Store) execute(q Command) Response {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if q.At < now.Unix()-300 || q.At > now.Unix()+300 {
		return fail("请检查系统时间后再试")
	}
	db := s.db
	if !now.Before(s.nextCleanup) {
		dirty := false
		for id, it := range db.Requests {
			if it.Status == "accepted" {
				continue
			} // Retain undelivered approvals across long offline periods.
			age := now.Sub(time.Unix(it.Created, 0))
			if age >= Lifetime && (it.Status == "pending" || age >= Lifetime+7*24*time.Hour) {
				if !dirty {
					db.Requests = maps.Clone(db.Requests)
					dirty = true
				}
				if age >= Lifetime+7*24*time.Hour {
					delete(db.Requests, id)
				} else {
					it.Status = "expired"
					it.ReceiverDone = true
					db.Requests[id] = it
				}
			}
		}
		if dirty && s.commit(db) != nil {
			return fail("申请暂时无法保存")
		}
		s.nextCleanup = now.Add(time.Minute)
	}
	num := q.Self.Number
	if num == "" && q.Action == "sync" {
		for n, a := range db.Devices {
			if a.Card.ID == q.Self.ID || a.Card.Verify == q.Self.Verify {
				q.Self.Number = n
				if q.Self.Binding() != a.Card.Binding() {
					return fail("设备身份不匹配")
				}
				return Response{Number: n}
			}
		}
		if len(db.Devices) >= 10000 {
			return fail("设备注册已达上限")
		}
		for {
			n, e := rand.Int(rand.Reader, big.NewInt(900000000))
			if e != nil {
				return fail("无法生成设备 ID")
			}
			num = fmt.Sprint(n.Int64() + 100000000)
			if _, exists := db.Devices[num]; !exists {
				break
			}
		}
		c := q.Self
		c.Number = num
		c.Name = ""
		db.Devices = maps.Clone(db.Devices)
		db.Devices[num] = account{Card: c}
		if s.commit(db) != nil {
			return fail("无法保存设备 ID")
		}
		return Response{Number: num}
	}
	a, ok := db.Devices[num]
	if !ok || q.Self.Binding() != a.Card.Binding() {
		return fail("设备身份与注册信息不符")
	}
	if q.Action == "lookup" {
		b, found := db.Devices[q.Target]
		if !found || slices.Contains(b.Blocked, num) || q.Target == num {
			return fail("无法向该设备发送申请，请核对设备 ID")
		}
		return Response{Number: num, Found: &b.Card}
	}
	if q.Action == "sync" {
		v := Response{Number: num, Blocked: slices.Clone(a.Blocked)}
		for _, it := range db.Requests {
			if it.Offer.Self.Number == num && !it.SenderDone || it.Offer.Target == num && !it.ReceiverDone {
				if it.Status == "pending" && now.Unix() >= it.Created+int64(Lifetime/time.Second) {
					if it.Offer.Target == num {
						continue
					}
					it.Status = "expired"
				}
				v.Items = append(v.Items, it)
			}
		}
		sort.Slice(v.Items, func(i, j int) bool { return v.Items[i].Created > v.Items[j].Created })
		return v
	}
	if q.Seq <= a.Seq {
		return fail("操作已处理，请刷新")
	}
	a.Seq = q.Seq
	db.Requests = maps.Clone(db.Requests)
	switch q.Action {
	case "send":
		b, found := db.Devices[q.Target]
		if !found || q.Target == num || q.Binding != b.Card.Binding() || slices.Contains(b.Blocked, num) || slices.Contains(a.Blocked, q.Target) {
			return fail("无法向该设备发送申请")
		}
		if Decode(q.ID, 24) == nil || len(q.Sealed) < 100 || len(q.Sealed) > 1024 || len(q.Ack) != 0 {
			return fail("申请无效")
		}
		if _, ok := db.Requests[q.ID]; ok {
			return fail("请勿重复发送")
		}
		incoming, outgoing := 0, 0
		for _, it := range db.Requests {
			if it.Offer.Self.Number == num && !it.SenderDone {
				outgoing++
			}
			if it.Offer.Target == q.Target && !it.ReceiverDone {
				incoming++
			}
			if it.Status == "pending" || it.Status == "accepted" {
				if it.Offer.Self.Number == num && it.Offer.Target == q.Target || it.Offer.Self.Number == q.Target && it.Offer.Target == num {
					return fail("已有申请，请查看我的设备")
				}
			}
		}
		if outgoing >= 32 || incoming >= 64 || len(db.Requests) >= 4096 {
			return fail("待处理申请过多，请稍后再试")
		}
		db.Requests[q.ID] = Item{Offer: q, Created: now.Unix(), Status: "pending"}
	case "approve", "decline", "withdraw", "block":
		it, ok := db.Requests[q.ID]
		if !ok || it.Status != "pending" || now.Unix() >= it.Created+int64(Lifetime/time.Second) || q.Binding != it.Offer.Signature {
			return fail("申请已处理或过期")
		}
		if q.Action == "withdraw" {
			if it.Offer.Self.Number != num {
				return fail("只能撤回自己的申请")
			}
			delete(db.Requests, q.ID)
		} else {
			if it.Offer.Target != num {
				return fail("只能处理发给本机的申请")
			}
			if q.Action == "approve" {
				if q.Sealed != "" || len(q.Ack) != 0 || q.Target != "" {
					return fail("申请无效")
				}
				it.Approval = &q
				it.Status = "accepted"
			} else {
				if q.Action == "block" {
					if len(a.Blocked) >= 128 {
						return fail("屏蔽列表已满")
					}
					a.Blocked = append(slices.Clone(a.Blocked), it.Offer.Self.Number)
				}
				it.Status = "declined"
				it.ReceiverDone = true
				it.Offer.Sealed = ""
			}
			db.Requests[q.ID] = it
		}
	case "unblock":
		a.Blocked = slices.DeleteFunc(slices.Clone(a.Blocked), func(n string) bool { return n == q.Target })
	case "ack":
		for _, id := range q.Ack {
			it, ok := db.Requests[id]
			if !ok || it.Status == "pending" {
				continue
			}
			if it.Offer.Target == num {
				it.ReceiverDone = true
			}
			if it.Offer.Self.Number == num {
				it.SenderDone = true
			}
			if it.SenderDone && it.ReceiverDone {
				delete(db.Requests, id)
			} else {
				db.Requests[id] = it
			}
		}
	default:
		return fail("不支持的申请操作")
	}
	db.Devices = maps.Clone(db.Devices)
	db.Devices[num] = a
	if s.commit(db) != nil {
		return fail("申请保存失败，请稍后重试")
	}
	return Response{Number: num}
}

// Registered is read-only and never promotes a directory entry to a pairing.
func (s *Store) Registered(number, id string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.db.Devices[number]
	if !ok || a.Card.ID != id {
		return "", false
	}
	return a.Card.Verify, true
}
