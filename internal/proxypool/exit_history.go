package proxypool

import (
	"database/sql"
	"errors"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// 账号出口历史独立于代理池配置。所有访问都持有 Manager.mu，首次写入才建库。
type exitHistory struct {
	db      *sql.DB
	ordered *sql.Stmt
}

type ExitRecord struct {
	IP        string    `json:"ip"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

func (h *exitHistory) close() {
	if h.db != nil {
		h.ordered.Close()
		h.db.Close()
		*h = exitHistory{}
	}
}

func (m *Manager) openExitHistoryLocked(create bool) error {
	if m.closed {
		return errors.New("proxy pool is closed")
	}
	if m.history.db != nil {
		return nil
	}
	path := ":memory:"
	if m.path != "" {
		path = strings.TrimSuffix(m.path, filepath.Ext(m.path)) + "-exits.sqlite"
		flags := os.O_RDWR
		if create {
			flags |= os.O_CREATE
		}
		f, err := os.OpenFile(path, flags, 0o600)
		if !create && os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	} else if !create {
		return nil
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
		PRAGMA busy_timeout = 1000;
		CREATE TABLE IF NOT EXISTS account_exits (
			uid TEXT NOT NULL, ip TEXT NOT NULL,
			first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL,
			PRIMARY KEY (uid, ip)
		) WITHOUT ROWID;
		CREATE INDEX IF NOT EXISTS account_exits_recent ON account_exits(uid, last_seen DESC, ip);`)
	if err != nil {
		db.Close()
		return err
	}
	ordered, err := db.Prepare(`SELECT ip FROM account_exits WHERE uid = ? ORDER BY last_seen DESC, ip`)
	if err != nil {
		db.Close()
		return err
	}
	m.history = exitHistory{db: db, ordered: ordered}
	return nil
}

// 按索引顺序查找该账号最近可用的出口，命中即停。older 表示跳过了更近的 IP。
func (h *exitHistory) match(uid string, available func(string) bool) (ip string, older bool, err error) {
	if h.ordered == nil {
		return "", false, nil
	}
	rows, err := h.ordered.Query(uid)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	for rows.Next() {
		if err := rows.Scan(&ip); err != nil {
			return "", false, err
		}
		if available(ip) {
			return ip, older, nil
		}
		older = true
	}
	return "", false, rows.Err()
}

// 只记探测到的 IP。代理 URL 的主机可能是共享入口，不能用它推断出口。
func exitIP(raw string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil || addr.Zone() != "" {
		return ""
	}
	return addr.Unmap().String()
}

// 绑定早于首次探测（含升级前已有的绑定）以及节点换 IP 时，通过探测补记。
func (m *Manager) rememberProbedExitLocked(id, raw string) {
	ip := exitIP(raw)
	if ip == "" {
		return
	}
	exits := make(map[string]string)
	for uid, b := range m.data.Bindings {
		if b.ProxyID == id {
			exits[uid] = ip
		}
	}
	m.recordExitsLocked(exits)
}

// 代理配置写入成功后、清除旧节点画像前调用。解绑和批量清池时补记旧出口，
// 新绑定只记已经探测到的 IP，未知时等待下次探测。
func (m *Manager) rememberBindingChangesLocked(next map[string]Binding) {
	exits := make(map[string]string)
	for uid, old := range m.data.Bindings {
		if old.ProxyID != next[uid].ProxyID {
			if ip := exitIP(m.exit[old.ProxyID].IP); ip != "" {
				exits[uid] = ip
			}
		}
	}
	for uid, b := range next {
		if b.ProxyID != m.data.Bindings[uid].ProxyID {
			if ip := exitIP(m.exit[b.ProxyID].IP); ip != "" {
				exits[uid] = ip
			}
		}
	}
	m.recordExitsLocked(exits)
}

func (m *Manager) recordExitsLocked(exits map[string]string) {
	if len(exits) == 0 {
		return
	}
	err := m.openExitHistoryLocked(true)
	if err == nil {
		err = saveExits(m.history.db, exits)
	}
	if err != nil {
		log.Printf("[proxypool] 保存账号出口历史失败: %v", err)
	}
}

func saveExits(db *sql.DB, exits map[string]string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO account_exits (uid, ip, first_seen, last_seen) VALUES (?, ?, ?, ?)
		ON CONFLICT(uid, ip) DO UPDATE SET last_seen = excluded.last_seen`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := time.Now().UnixNano()
	for uid, ip := range exits {
		if _, err := stmt.Exec(uid, ip, now, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RecentExits 给账号详情展示最近 10 个不同出口。换池匹配使用完整历史。
func (m *Manager) RecentExits(uid string) ([]ExitRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.openExitHistoryLocked(false); err != nil || m.history.db == nil {
		return nil, err
	}
	rows, err := m.history.db.Query(`SELECT ip, first_seen, last_seen FROM account_exits
		WHERE uid = ? ORDER BY last_seen DESC, ip LIMIT 10`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []ExitRecord
	for rows.Next() {
		var record ExitRecord
		var first, last int64
		if err := rows.Scan(&record.IP, &first, &last); err != nil {
			return nil, err
		}
		record.FirstSeen = time.Unix(0, first).UTC()
		record.LastSeen = time.Unix(0, last).UTC()
		records = append(records, record)
	}
	return records, rows.Err()
}
