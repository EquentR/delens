package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)

// RulesChannel 是配置变更通知使用的 PostgreSQL 通道名。
//
// 规则、自定义分类与问题档案的变更共用这一个通道（沿用历史名称）：监听器收到任何通知都会
// 全量重载整套配置，所以范围只用于日志与排查，不影响行为。
const RulesChannel = "delens_rules"

// RuleChange 是配置变更通知的载荷：只含变更范围与配置集版本，不含任何配置内容。
type RuleChange struct {
	Scope   string `json:"scope"`
	Version int64  `json:"version"`
}

// 配置变更通知的范围标识。config 表示一次多类配置的批量写入（CLI 导入）。
const (
	ruleChangeScope        = "rules"
	categoryChangeScope    = "categories"
	profileChangeScope     = "profiles"
	configChangeScope      = "config"
	upstreamChangeScope    = "upstreams"
	settingsChangeScope    = "settings"
	policyGroupChangeScope = "policy_groups"
	telemetryChangeScope   = "telemetry"
)

// NotifyConn 是 LISTEN 专用的独立 pgx 连接（ADR-0006），不占用 GORM 连接池。
// 同一时刻只能由一个 goroutine 调用 WaitForNotification。
type NotifyConn struct {
	conn *pgx.Conn
}

// DialNotify 建立独立的 pgx 连接并 LISTEN channel。失败时返回的错误已移除连接串中的密码。
func (s *Store) DialNotify(ctx context.Context, channel string) (*NotifyConn, error) {
	conn, err := pgx.Connect(ctx, s.dsn)
	if err != nil {
		return nil, fmt.Errorf("建立监听连接失败：%s", redact(err.Error(), s.dsn))
	}
	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		closeConn(conn)
		return nil, fmt.Errorf("执行 LISTEN %s 失败：%s", channel, redact(err.Error(), s.dsn))
	}
	return &NotifyConn{conn: conn}, nil
}

// WaitForNotification 阻塞直到收到一条通知并返回其载荷；连接中断或 ctx 取消时返回错误。
func (c *NotifyConn) WaitForNotification(ctx context.Context) (string, error) {
	n, err := c.conn.WaitForNotification(ctx)
	if err != nil {
		return "", err
	}
	return n.Payload, nil
}

// closeTimeout 限制关闭握手的等待时间：数据库不可达时不能让关闭路径长时间阻塞。
const closeTimeout = 3 * time.Second

func closeConn(conn *pgx.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	return conn.Close(ctx)
}

// Close 关闭监听连接，等待握手不超过 closeTimeout。
func (c *NotifyConn) Close() error {
	return closeConn(c.conn)
}

// notifyRuleChange 在事务 tx 内发出规则变更通知。通知在事务提交时才会投递，回滚则丢弃。
func notifyRuleChange(tx *gorm.DB, version int64) error {
	return notifyChange(tx, ruleChangeScope, version)
}

// notifyChange 在事务 tx 内发出指定范围的配置变更通知。通知在事务提交时才会投递，回滚则丢弃。
func notifyChange(tx *gorm.DB, scope string, version int64) error {
	payload, err := json.Marshal(RuleChange{Scope: scope, Version: version})
	if err != nil {
		return err
	}
	return tx.Exec(`SELECT pg_notify(?, ?)`, RulesChannel, string(payload)).Error
}
