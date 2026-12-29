package ledger

import (
	"context"
	"encoding/json"
	"time"
)

// PostgreSQL sums bigint in exact numeric arithmetic. Cast aggregates to
// decimal text at the boundary, including discrepancies beyond int64.
const differences = `
WITH lines AS (
 SELECT e.*,a.owner_type,a.owner_id FROM ledger_entries e JOIN accounts a ON a.id=e.account_id WHERE e.currency=$1
), totals AS (
 SELECT t.id,t.kind,t.reversal_of,t.request_id,count(l.txn_id) n,coalesce(sum(l.delta_minor),0) net,
 sum(l.delta_minor) FILTER (WHERE l.owner_type='user') customer,
 sum(l.delta_minor) FILTER (WHERE l.owner_type='clearing') clearing,
 sum(l.delta_minor) FILTER (WHERE l.owner_type='sales') sales,
 sum(l.delta_minor) FILTER (WHERE l.owner_type='suspense') suspense
 FROM ledger_transactions t LEFT JOIN lines l ON l.txn_id=t.id WHERE t.currency=$1 GROUP BY t.id
), mismatch(category,object_id,expected,actual,request_id,reference) AS (
 SELECT 'posting',id,'0',net::text,request_id,NULL::text FROM totals WHERE n<2 OR net<>0
 UNION ALL
 SELECT 'account',a.id,coalesce(sum(l.delta_minor),0)::text,a.balance_minor::text,NULL,NULL
 FROM accounts a LEFT JOIN lines l ON l.account_id=a.id WHERE a.currency=$1 GROUP BY a.id
 HAVING coalesce(sum(l.delta_minor),0)<>a.balance_minor
 UNION ALL
 SELECT 'payment',o.id,o.amount_minor::text,p.amount_minor::text,t.request_id,p.provider_txn
 FROM orders o LEFT JOIN payments p ON p.id=o.settled_payment_id LEFT JOIN totals t ON t.id=p.txn_id
 WHERE o.currency=$1 AND (
   (o.pay_state IN ('paid','refund_pending','refunded')) IS DISTINCT FROM (o.settled_payment_id IS NOT NULL)
   OR (p.id IS NOT NULL AND (
      p.order_id<>o.id OR p.currency<>o.currency OR p.amount_minor<>o.amount_minor OR p.state<>'succeeded' OR t.n<>2
      OR (o.kind IN ('purchase','renew') AND p.channel_id='balance' AND (
          t.kind IS DISTINCT FROM o.kind
          OR NOT EXISTS(SELECT FROM lines l WHERE l.txn_id=t.id AND owner_type='user' AND l.owner_id=o.user_id)
          OR t.customer IS DISTINCT FROM -o.amount_minor OR t.sales IS DISTINCT FROM o.amount_minor))
      OR (o.kind IN ('purchase','renew') AND p.channel_id<>'balance' AND (
          t.kind IS DISTINCT FROM ('external_'||o.kind)
          OR t.clearing IS DISTINCT FROM -o.amount_minor OR t.sales IS DISTINCT FROM o.amount_minor))
      OR (o.kind='topup' AND (
          t.kind IS DISTINCT FROM 'topup'
          OR NOT EXISTS(SELECT FROM lines l WHERE l.txn_id=t.id AND owner_type='user' AND l.owner_id=o.user_id)
          OR t.customer IS DISTINCT FROM o.amount_minor OR t.clearing IS DISTINCT FROM -o.amount_minor)))))
 UNION ALL
 SELECT 'payment',p.id,p.amount_minor::text,t.suspense::text,t.request_id,p.provider_txn
 FROM payments p LEFT JOIN totals t ON t.id=p.txn_id
 WHERE p.currency=$1 AND (
   (p.state='succeeded' AND NOT EXISTS(SELECT FROM orders o WHERE o.settled_payment_id=p.id))
   OR (p.state IN ('suspense','mismatch') AND p.txn_id IS NOT NULL AND (
       t.kind IS DISTINCT FROM 'suspense' OR t.n<>2 OR t.clearing IS DISTINCT FROM -p.amount_minor OR t.suspense IS DISTINCT FROM p.amount_minor)))
 UNION ALL
 SELECT 'refund',o.id,o.amount_minor::text,r.amount_minor::text,t.request_id,r.refund_no
 FROM orders o JOIN payments p ON p.id=o.settled_payment_id
 LEFT JOIN refunds r ON r.payment_id=p.id AND r.state IN ('pending','succeeded','manual')
 LEFT JOIN totals t ON t.id=r.txn_id
 WHERE o.currency=$1 AND (
   (o.pay_state='refunded' AND (r.id IS NULL OR r.state<>'succeeded'))
   OR (o.pay_state='refund_pending' AND (r.id IS NULL OR r.state NOT IN ('pending','manual')))
   OR (o.pay_state='paid' AND r.id IS NOT NULL)
   OR (r.id IS NOT NULL AND r.state='succeeded' AND (
       r.amount_minor<>p.amount_minor OR r.currency<>p.currency OR t.kind IS DISTINCT FROM 'reversal'
       OR t.reversal_of IS DISTINCT FROM p.txn_id
       OR EXISTS(SELECT account_id FROM lines WHERE txn_id IN (p.txn_id,r.txn_id) GROUP BY account_id HAVING count(*)<>2 OR sum(delta_minor)<>0))))
 UNION ALL
 SELECT 'refund',r.id,p.amount_minor::text,r.amount_minor::text,t.request_id,r.refund_no
 FROM refunds r JOIN payments p ON p.id=r.payment_id LEFT JOIN totals t ON t.id=r.txn_id
 WHERE r.currency=$1 AND p.state IN ('suspense','mismatch') AND p.txn_id IS NOT NULL AND r.state='succeeded' AND (
   r.amount_minor<>p.amount_minor OR r.currency<>p.currency OR t.kind IS DISTINCT FROM 'reversal'
   OR t.reversal_of IS DISTINCT FROM p.txn_id
   OR EXISTS(SELECT account_id FROM lines WHERE txn_id IN (p.txn_id,r.txn_id) GROUP BY account_id HAVING count(*)<>2 OR sum(delta_minor)<>0))
 UNION ALL
 SELECT 'unlinked',t.id,NULL,coalesce(t.customer,t.suspense,t.sales)::text,t.request_id,NULL FROM totals t
 WHERE NOT EXISTS(SELECT FROM payments p WHERE p.txn_id=t.id) AND NOT EXISTS(SELECT FROM refunds r WHERE r.txn_id=t.id)
)
SELECT coalesce(jsonb_agg(jsonb_build_object('category',category,'objectId',object_id,
 'expectedMinor',expected,'actualMinor',actual,'requestId',request_id,'reference',reference) ORDER BY category,object_id),'[]') FROM mismatch`

type Run struct {
	ID          string          `json:"id"`
	Request     string          `json:"requestId"`
	Checked     time.Time       `json:"checkedAt"`
	Differences json.RawMessage `json:"differences"`
}

func (s Store) Reconcile(ctx context.Context, actor, request string) (Run, error) {
	var report Run
	var frozen bool
	if err := s.Tx.QueryRowContext(ctx, "SELECT frozen FROM ledger_control WHERE currency=$1 FOR UPDATE", s.Currency).Scan(&frozen); err != nil {
		return report, err
	}
	// Take the statement snapshot after waiting for all prior postings.
	var raw []byte
	if err := s.Tx.QueryRowContext(ctx, differences, s.Currency).Scan(&raw); err != nil {
		return report, err
	}
	err := s.Tx.QueryRowContext(ctx, `INSERT INTO reconciliation_runs(currency,actor,request_id,differences)
 VALUES($1,$2,$3,$4) RETURNING id,checked_at,jsonb_array_length(differences)>0`, s.Currency, actor, request, string(raw)).Scan(&report.ID, &report.Checked, &frozen)
	if err != nil {
		return report, err
	}
	report.Request, report.Differences, report.Checked = request, raw, report.Checked.UTC()
	_, err = s.Tx.ExecContext(ctx, "UPDATE ledger_control SET frozen=$2 WHERE currency=$1", s.Currency, frozen)
	return report, err
}

type Overview struct {
	Currency string `json:"currency"`
	Frozen   bool   `json:"frozen"`
	Wallets  string `json:"walletsMinor"`
	Sales    string `json:"salesMinor"`
	Clearing string `json:"clearingMinor"`
	Suspense string `json:"suspenseMinor"`
	Postings int64  `json:"postings"`
	Runs     []Run  `json:"runs"`
}

func (s Store) Overview(ctx context.Context) (Overview, error) {
	out := Overview{Currency: s.Currency, Runs: []Run{}}
	err := s.Tx.QueryRowContext(ctx, `SELECT c.frozen,coalesce(sum(a.balance_minor) FILTER(WHERE owner_type='user'),0)::text,
 coalesce(sum(a.balance_minor) FILTER(WHERE owner_type='sales'),0)::text,
 coalesce(sum(a.balance_minor) FILTER(WHERE owner_type='clearing'),0)::text,
 coalesce(sum(a.balance_minor) FILTER(WHERE owner_type='suspense'),0)::text,
 (SELECT count(*) FROM ledger_transactions WHERE currency=$1)
 FROM ledger_control c JOIN accounts a USING(currency) WHERE currency=$1 GROUP BY c.frozen`, s.Currency).Scan(&out.Frozen, &out.Wallets, &out.Sales, &out.Clearing, &out.Suspense, &out.Postings)
	if err != nil {
		return out, err
	}
	rows, err := s.Tx.QueryContext(ctx, `SELECT id,request_id,checked_at,differences FROM reconciliation_runs WHERE currency=$1 ORDER BY checked_at DESC LIMIT 10`, s.Currency)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var r Run
		var raw []byte
		if err = rows.Scan(&r.ID, &r.Request, &r.Checked, &raw); err != nil {
			return out, err
		}
		r.Checked, r.Differences = r.Checked.UTC(), raw
		out.Runs = append(out.Runs, r)
	}
	return out, rows.Err()
}
