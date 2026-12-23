package keyrisk

import (
	"context"
	"errors"
	"net/netip"
)

// AddObservedIPRule adds one exact observed address to the affected user's own
// key ACL. The event, key, owner, episode, and IP are verified under row locks.
func (s *Service) AddObservedIPRule(ctx context.Context, userID, eventID, generation, keyID int64, address, action string) (string, error) {
	ip, err := netip.ParseAddr(address)
	if err != nil || ip.Zone() != "" || (action != "whitelist" && action != "blacklist") {
		return "", errors.New("invalid observed IP rule")
	}
	address = ip.Unmap().String()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	var lockedKeyID int64
	err = tx.QueryRowContext(ctx, `SELECT k.id FROM key_risk_events e
 JOIN api_keys k ON e.subject=k.id::text
 WHERE e.id=$1 AND e.generation=$2 AND e.rule='key_ip_spread' AND e.state='pending'
 AND k.id=$3 AND k.user_id=$4 AND k.deleted_at IS NULL AND k.status='active'
 AND (k.expires_at IS NULL OR k.expires_at>clock_timestamp())
 AND jsonb_array_length(e.evidence->'key_ids')=1
 AND e.evidence->'key_ids' @> jsonb_build_array(k.id)
 AND e.evidence->'user_ids' @> jsonb_build_array(k.user_id)
 AND e.evidence->'ips' @> jsonb_build_array($5::text)
 FOR UPDATE OF e,k`, eventID, generation, keyID, userID, address).Scan(&lockedKeyID)
	if err != nil {
		return "", err
	}
	var key string
	err = tx.QueryRowContext(ctx, `UPDATE api_keys k SET
 ip_whitelist=CASE WHEN $2='whitelist' THEN (
   SELECT jsonb_agg(rule ORDER BY rule) FROM (
     SELECT DISTINCT value AS rule FROM jsonb_array_elements_text(COALESCE(k.ip_whitelist,'[]'::jsonb) || jsonb_build_array($3::text)) AS entry(value)
   ) merged
 ) ELSE k.ip_whitelist END,
 ip_blacklist=CASE WHEN $2='blacklist' THEN (
   SELECT jsonb_agg(rule ORDER BY rule) FROM (
     SELECT DISTINCT value AS rule FROM jsonb_array_elements_text(COALESCE(k.ip_blacklist,'[]'::jsonb) || jsonb_build_array($3::text)) AS entry(value)
   ) merged
 ) ELSE k.ip_blacklist END,
 updated_at=now()
 WHERE k.id=$1 AND k.user_id=$4 AND k.deleted_at IS NULL AND k.status='active'
 AND (k.expires_at IS NULL OR k.expires_at>clock_timestamp())
 RETURNING k.key`, lockedKeyID, action, address, userID).Scan(&key)
	if err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return key, nil
}

// ObservedIPs returns only canonical IP literals, never CIDRs, from one event.
func ObservedIPs(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, value := range raw {
		address, err := netip.ParseAddr(value)
		if err != nil || address.Zone() != "" {
			continue
		}
		value = address.Unmap().String()
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
