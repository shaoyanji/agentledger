package api

// viewerHTML is a single-file, dependency-free P&L viewer. It reads the same
// JSON endpoints the API serves, so it works with no build step and no CDN.
const viewerHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>agentledger — P&amp;L</title>
<style>
  :root {
    --bg: #0b0d10; --panel: #14181d; --line: #232a32;
    --fg: #e6edf3; --muted: #8b98a5;
    --pos: #3fb950; --neg: #f85149; --accent: #58a6ff;
  }
  @media (prefers-color-scheme: light) {
    :root { --bg:#ffffff; --panel:#f6f8fa; --line:#d8dee4; --fg:#1f2328; --muted:#656d76;
            --pos:#1a7f37; --neg:#cf222e; --accent:#0969da; }
  }
  * { box-sizing: border-box; }
  body { margin:0; background:var(--bg); color:var(--fg);
         font:14px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace; }
  header { padding:20px 24px; border-bottom:1px solid var(--line);
           display:flex; flex-wrap:wrap; gap:12px; align-items:baseline; }
  h1 { font-size:16px; margin:0; font-weight:600; letter-spacing:.02em; }
  .agent { color:var(--muted); font-size:13px; }
  .badge { margin-left:auto; padding:3px 10px; border-radius:999px; font-size:12px;
           border:1px solid var(--line); }
  .badge.ok { color:var(--pos); border-color:var(--pos); }
  .badge.bad { color:var(--neg); border-color:var(--neg); }
  main { padding:24px; display:grid; gap:24px; }
  .cards { display:grid; gap:12px; grid-template-columns:repeat(auto-fit,minmax(160px,1fr)); }
  .card { background:var(--panel); border:1px solid var(--line); border-radius:8px; padding:14px 16px; }
  .card .k { color:var(--muted); font-size:11px; text-transform:uppercase; letter-spacing:.08em; }
  .card .v { font-size:22px; margin-top:6px; font-variant-numeric:tabular-nums; }
  .card .v.pos { color:var(--pos); } .card .v.neg { color:var(--neg); }
  .panel { background:var(--panel); border:1px solid var(--line); border-radius:8px; overflow:hidden; }
  .panel h2 { font-size:12px; text-transform:uppercase; letter-spacing:.08em;
              color:var(--muted); margin:0; padding:12px 16px; border-bottom:1px solid var(--line); }
  .wrap { overflow-x:auto; }
  table { border-collapse:collapse; width:100%; font-size:13px; }
  th,td { text-align:left; padding:9px 16px; border-bottom:1px solid var(--line); white-space:nowrap; }
  th { color:var(--muted); font-weight:500; font-size:11px; text-transform:uppercase; letter-spacing:.06em; }
  tr:last-child td { border-bottom:none; }
  td.num { text-align:right; font-variant-numeric:tabular-nums; }
  .rev { color:var(--pos); } .cost { color:var(--neg); }
  .hash { color:var(--muted); font-size:12px; }
  a { color:var(--accent); text-decoration:none; } a:hover { text-decoration:underline; }
  .empty { padding:24px 16px; color:var(--muted); }
  footer { padding:0 24px 32px; color:var(--muted); font-size:12px; }
</style>
</head>
<body>
<header>
  <h1>agentledger</h1>
  <span class="agent" id="agent">loading…</span>
  <span class="badge" id="status">checking</span>
</header>
<main>
  <div class="cards" id="cards"></div>
  <div class="panel">
    <h2>Ledger</h2>
    <div class="wrap">
      <table>
        <thead><tr>
          <th>#</th><th>Time</th><th>Kind</th><th>Category</th>
          <th style="text-align:right">Amount</th><th>Ref</th><th>Hash</th>
        </tr></thead>
        <tbody id="rows"><tr><td colspan="7" class="empty">loading…</td></tr></tbody>
      </table>
    </div>
  </div>
</main>
<footer id="foot"></footer>
<script>
const fmt = (micros, cur) => {
  const neg = micros < 0, m = Math.abs(micros);
  const s = (m / 1e6).toFixed(6).replace(/0+$/, '').replace(/\.$/, '');
  return (neg ? '-' : '') + s + ' ' + cur;
};
const esc = s => String(s == null ? '' : s).replace(/[&<>"']/g,
  c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));

async function load() {
  try {
    const [tRes, eRes, vRes] = await Promise.all([
      fetch('/totals'), fetch('/entries'), fetch('/verify')
    ]);
    const t = await tRes.json(), e = await eRes.json(), v = await vRes.json();
    document.getElementById('agent').textContent = t.agent || '';

    const badge = document.getElementById('status');
    badge.textContent = v.ok ? 'verified' : 'FAILED';
    badge.className = 'badge ' + (v.ok ? 'ok' : 'bad');

    const cards = [];
    for (const row of (t.totals || [])) {
      cards.push(card('revenue', fmt(row.revenue_micros, row.currency), 'pos'));
      cards.push(card('cost', fmt(row.cost_micros, row.currency), 'neg'));
      cards.push(card('net', fmt(row.net_micros, row.currency), row.net_micros >= 0 ? 'pos' : 'neg'));
      cards.push(card('entries', String(row.entries), ''));
    }
    document.getElementById('cards').innerHTML = cards.join('') ||
      '<div class="card"><div class="k">ledger</div><div class="v">empty</div></div>';

    const rows = (e.entries || []).map(en => {
      const cls = en.kind === 'revenue' ? 'rev' : 'cost';
      const sign = en.kind === 'revenue' ? '+' : '−';
      const ref = en.ref
        ? (/^https?:/.test(en.ref) ? '<a href="' + esc(en.ref) + '" rel="noopener">link</a>' : esc(en.ref))
        : '';
      return '<tr>' +
        '<td class="hash">' + en.seq + '</td>' +
        '<td class="hash">' + esc(new Date(en.time).toISOString().replace('T',' ').slice(0,19)) + '</td>' +
        '<td class="' + cls + '">' + esc(en.kind) + '</td>' +
        '<td>' + esc(en.category) + '</td>' +
        '<td class="num ' + cls + '">' + sign + fmt(en.amount_micros, en.currency) + '</td>' +
        '<td class="hash">' + ref + '</td>' +
        '<td class="hash">' + esc((en.hash || '').slice(0, 12)) + '…</td>' +
        '</tr>';
    });
    document.getElementById('rows').innerHTML = rows.join('') ||
      '<tr><td colspan="7" class="empty">no entries yet</td></tr>';

    document.getElementById('foot').textContent =
      'digest ' + (v.digest || '').slice(0, 16) + '…  ·  merkle ' +
      (v.merkle_root || '—').slice(0, 16) + (v.merkle_root ? '…' : '');
  } catch (err) {
    document.getElementById('status').textContent = 'error';
    document.getElementById('status').className = 'badge bad';
    document.getElementById('rows').innerHTML =
      '<tr><td colspan="7" class="empty">' + esc(err.message) + '</td></tr>';
  }
}
function card(k, v, cls) {
  return '<div class="card"><div class="k">' + k + '</div>' +
         '<div class="v ' + cls + '">' + esc(v) + '</div></div>';
}
load();
setInterval(load, 5000);
</script>
</body>
</html>
`
