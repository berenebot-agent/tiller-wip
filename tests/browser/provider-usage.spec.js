const { test, expect } = require('@playwright/test');
const { openAdmin } = require('./helpers');

// A subscription provider shows compact quota bars only — no cost line, no plan
// name. (Pay-per-token cost rendering is covered by the Go cost/aggregation
// tests; the browser harness has no costed Activity to drive it here.)
test('subscription provider cards show compact quota bars without cost', async ({ page }) => {
  await page.route(/\/api\/admin\/providers\?/, route => route.fulfill({ json: { data: [{ id: 'sub', name: 'subscription', type: 'codex-subscription', enabled: true, protocols: ['responses'], available_model_count: 1, model_count: 1 }] } }));
  await page.route('**/api/admin/models?all=1', route => route.fulfill({ json: { data: [{ id: 'model', provider_id: 'sub', provider_name: 'subscription', canonical_model_id: 'subscription/model', upstream_model_id: 'model', available: true }] } }));
  await page.route('**/api/admin/quota', route => route.fulfill({ json: { providers: { sub: { available: true, plan: 'Pro', fetched_at: '2026-09-30T12:00:00Z', windows: [{ label: '5h', used_percent: 35 }, { label: 'weekly', used_percent: 55 }] } } } }));
  await openAdmin(page);
  await page.locator('a[data-view="providers"]').first().click();
  const card = page.locator('[data-provider-id="sub"]');
  await expect(card.locator('progress')).toHaveCount(2);
  await expect(card.locator('progress').first()).toHaveAttribute('value', '35');
  await expect(card).toContainText('55% used');
  // The plan name and any cost line are gone for a subscription provider.
  await expect(card).not.toContainText('Pro');
  await expect(card).not.toContainText('est.');
  await expect(card.locator('.provider-cost')).toHaveCount(0);
  await expect(page.locator('#account-quota-card')).toHaveCount(0);
});

// An Ollama Cloud card shows the two subscription windows plus a purchased
// "credits" window that carries a remaining USD amount and no percentage, so it
// renders "$ left" rather than a bar or "Unlimited".
test('ollama cloud card shows percentage windows and a credits balance', async ({ page }) => {
  await page.route(/\/api\/admin\/providers\?/, route => route.fulfill({ json: { data: [{ id: 'ollama', name: 'ollama', type: 'ollama-cloud', enabled: true, protocols: ['chat'], available_model_count: 1, model_count: 1 }] } }));
  await page.route('**/api/admin/models?all=1', route => route.fulfill({ json: { data: [{ id: 'model', provider_id: 'ollama', provider_name: 'ollama', canonical_model_id: 'ollama/model', upstream_model_id: 'model', available: true }] } }));
  await page.route('**/api/admin/quota', route => route.fulfill({ json: { providers: { ollama: { available: true, windows: [
    { label: 'session', used_percent: 27.66, resets_at: '2026-10-10T11:00:00Z' },
    { label: 'weekly', used_percent: 81.45 },
    { label: 'credits', remaining: 12.5 },
  ] } } } }));
  await openAdmin(page);
  await page.locator('a[data-view="providers"]').first().click();
  const card = page.locator('[data-provider-id="ollama"]');
  await expect(card).toContainText('28% used');
  await expect(card).toContainText('81% used');
  await expect(card).toContainText('$12.50 left');
  await expect(card).not.toContainText('Unlimited');
});

test('quota age and spinner show a running check then its cached result', async ({ page }) => {
  await page.route(/\/api\/admin\/providers\?/, route => route.fulfill({ json: { data: [{ id: 'sub', name: 'subscription', type: 'codex-subscription', enabled: true, protocols: ['responses'], available_model_count: 1, model_count: 1 }] } }));
  await page.route('**/api/admin/models?all=1', route => route.fulfill({ json: { data: [{ id: 'model', provider_id: 'sub', provider_name: 'subscription', canonical_model_id: 'subscription/model', upstream_model_id: 'model', available: true }] } }));
  let calls = 0;
  const timestamp = new Date().toISOString();
  await page.route('**/api/admin/quota', route => {
    calls++;
    route.fulfill({ json: {
      providers: { sub: { available: true, fetched_at: timestamp, windows: [{ label: '5h', used_percent: 42 }] } },
      poll_status: { sub: { refreshing: calls === 1, failed: false, last_success_at: timestamp, last_attempt_at: timestamp } },
    } });
  });
  await openAdmin(page);
  await page.locator('a[data-view="providers"]').first().click();
  const card = page.locator('[data-provider-id="sub"]');
  await expect(card.locator('.provider-quota-spinner')).toHaveCount(1);
  await expect(card).toContainText('Refreshing · last updated just now');
  await expect(card.locator('.provider-quota-spinner')).toHaveCount(0, { timeout: 6000 });
  await expect(card).toContainText('Updated just now');
  await expect(card.locator('progress')).toHaveAttribute('value', '42');
});

// A lost OAuth sign-in leaves cached quota behind, so the card greys it out.
test('oauth card greys out cached quota once sign-in is lost', async ({ page }) => {
  const card = (id, extra) => ({ id, name: id, type: 'codex-subscription', enabled: true, protocols: ['responses'], available_model_count: 1, model_count: 1, credential_configured: true, auth_state: 'connected', ...extra });
  await page.route(/\/api\/admin\/providers\?/, route => route.fulfill({ json: { data: [card('gone', { credential_configured: false, auth_state: '' }), card('expired', { auth_state: 'reconnect_required' }), card('fine')] } }));
  await page.route('**/api/admin/models?all=1', route => route.fulfill({ json: { data: [] } }));
  const snap = { available: true, windows: [{ label: '5h', used_percent: 35 }] };
  await page.route('**/api/admin/quota', route => route.fulfill({ json: { providers: { gone: snap, expired: snap, fine: snap } } }));
  await openAdmin(page);
  await page.locator('a[data-view="providers"]').first().click();
  for (const [id, label, note] of [['gone', 'Disconnected', 'Reconnect to see live usage'], ['expired', 'Reconnect needed', 'Sign in again to see live usage']]) {
    const failed = page.locator(`[data-provider-id="${id}"]`);
    await expect(failed.locator('.badge')).toHaveText(label);
    await expect(failed.locator('.provider-quota-note')).toHaveText(note);
  }
  const fine = page.locator('[data-provider-id="fine"]');
  await expect(fine.locator('.badge')).toHaveText('Enabled');
  await expect(fine.locator('progress')).toHaveCount(1);
  await expect(fine.locator('.provider-quota-note')).toHaveCount(0);
});
