const { test, expect } = require('@playwright/test');
const { openAdmin } = require('./helpers');

// Routers in the browser lanes run with DO_NOT_TRACK=1, so nothing here can
// send automatic telemetry, and feedback submissions are mocked in the page:
// no test contacts the production QuollCall collector.

const undecided = {
  state: 'undecided', renewal: false, unsaved: false, held: false, do_not_track: false, available: true,
  reporting: false, show_banner: true, collector: 'https://telemetry.hgolabs.com', operator: 'HGO Labs',
  interval_hours: 24, environment: 'self-hosted', platform: 'linux/amd64', version: 'dev', policy_version: 1,
};

test('consent banner offers two sharing buttons, a disable link and can be dismissed for the session', async ({ page }) => {
  await page.route('**/api/admin/telemetry?banner=1', route => route.fulfill({ json: { status: undecided } }));
  await openAdmin(page);
  const banner = page.locator('[data-telemetry-banner="local"]');
  await expect(banner).toBeVisible();
  await expect(banner.getByRole('heading', { name: 'Help improve Tiller Router' })).toBeVisible();
  await expect(banner).toContainText('never include prompts, completions, API keys, request contents or personal account information');
  const count = banner.getByRole('button', { name: 'Count my install' });
  const metadata = banner.getByRole('button', { name: 'Share usage metadata' });
  const decline = banner.getByRole('button', { name: 'Keep Data Sharing Disabled' });
  await expect(count).toBeVisible();
  await expect(metadata).toBeVisible();
  await expect(decline).toBeVisible();
  // The two sharing choices have equal prominence; declining is a text link.
  expect(await count.getAttribute('class')).toBe(await metadata.getAttribute('class'));
  expect(await decline.getAttribute('class')).toContain('btn-link');
  await expect(banner.getByRole('link', { name: 'View collected data' })).toBeVisible();

  await banner.getByRole('button', { name: 'Dismiss for now' }).click();
  await expect(banner).toBeHidden();
  await page.reload();
  await expect(page.locator('#app')).toBeVisible();
  await expect(banner).toBeHidden();
});

test('Keep Data Sharing Disabled records the decision on the server and hides the banner', async ({ page }) => {
  let shown = true;
  await page.route('**/api/admin/telemetry?banner=1', route => route.fulfill({ json: { status: { ...undecided, show_banner: shown } } }));
  await openAdmin(page);
  const banner = page.locator('[data-telemetry-banner="local"]');
  await expect(banner).toBeVisible();
  const consent = page.waitForResponse(r => r.url().endsWith('/api/admin/telemetry/consent') && r.request().method() === 'POST');
  shown = false;
  await banner.getByRole('button', { name: 'Keep Data Sharing Disabled' }).click();
  const response = await consent;
  expect(response.status()).toBe(200);
  expect((await response.json()).status.state).toBe('disabled');
  await expect(banner).toBeHidden();
});

test('Privacy & Telemetry settings disclose the catalogue and a local preview', async ({ page }) => {
  await openAdmin(page);
  await page.locator('a[data-view="settings"]').first().click();
  await page.locator('[data-settings-tab="privacy"]').click();
  const panel = page.locator('#settings-panel-privacy');
  await expect(panel).toBeVisible();
  await expect(page.locator('.settings-savebar')).toBeHidden();
  await expect(panel.locator('[data-telemetry-status]')).toBeVisible();
  await expect(panel).toContainText('https://telemetry.hgolabs.com');
  await expect(panel).toContainText('HGO Labs');
  await expect(panel).toContainText('Every 24 hours');
  await expect(panel).toContainText('DO_NOT_TRACK is set');
  await expect(panel).toContainText('persistent pseudonymous installation identifier');
  for (const field of ['providers_configured', 'requests_total', 'provider_attempts_total', 'all_providers_failed']) {
    await expect(panel.locator('.telemetry-catalog')).toContainText(field);
  }
  const preview = panel.locator('[data-telemetry-preview]');
  await expect(preview).toContainText('"consent_level": 2');
  await expect(preview).toContainText('"session_id": "00000000000000000000000000000000"');
  await expect(preview).toContainText('"requests_total"');
  await expect(panel.getByRole('button', { name: 'Count my install' })).toBeVisible();
  await expect(panel.getByRole('link', { name: 'QuollCall privacy and retention' })).toBeVisible();
});

test('feedback form keeps the message on failure and blocks duplicate submits', async ({ page }) => {
  await openAdmin(page);
  await page.locator('#open-feedback').click();
  const form = page.locator('#feedback-form');
  await expect(form).toBeVisible();
  await expect(form.locator('select[name="feedback_type"] option')).toHaveText(['General feedback', 'Feature request', 'Bug report']);
  await expect(page.locator('#feedback-context-preview')).toContainText('platform');
  await expect(page.locator('#feedback-disclosure')).toContainText('persistent pseudonymous identifier');
  await expect(form.locator('input[name="feedback_reply_email"]')).toHaveValue('');
  // Email and GitHub options are kept.
  await expect(page.locator('#feedback-shell')).toContainText('tiller-router@hgolabs.com');

  await form.locator('select[name="feedback_type"]').selectOption('bug');
  await form.locator('input[name="feedback_subject"]').fill('Browser test');
  await form.locator('textarea[name="feedback_message"]').fill('Something broke');

  await page.route('**/api/admin/feedback', route => route.request().method() === 'POST'
    ? route.fulfill({ status: 502, json: { error: { code: 'feedback_uncertain', message: 'Delivery could not be confirmed. Your message may already have been received; check before sending it again.' }, uncertain: true } })
    : route.continue());
  await form.getByRole('button', { name: 'Submit feedback' }).click();
  await expect(page.locator('#feedback-error')).toContainText('may already have been received');
  await expect(form.locator('textarea[name="feedback_message"]')).toHaveValue('Something broke');
  await expect(form.locator('input[name="feedback_subject"]')).toHaveValue('Browser test');

  await page.unroute('**/api/admin/feedback');
  let release;
  const held = new Promise(resolve => { release = resolve; });
  let posts = 0;
  let sent;
  await page.route('**/api/admin/feedback', async route => {
    if (route.request().method() !== 'POST') return route.continue();
    posts++;
    sent = route.request().postDataJSON();
    await held;
    await route.fulfill({ json: { ok: true } });
  });
  const submit = form.getByRole('button', { name: 'Submit feedback' });
  await submit.click();
  await expect(submit).toBeDisabled();
  await expect(page.locator('#feedback-status')).toContainText('Sending');
  await submit.click({ force: true }).catch(() => {});
  release();
  await expect(page.locator('#feedback-status')).toContainText('your feedback was sent');
  expect(posts).toBe(1);
  expect(sent).toEqual({ type: 'bug', subject: 'Browser test', message: 'Something broke', reply_email: '', include_context: false });
  await expect(form.locator('textarea[name="feedback_message"]')).toHaveValue('');
  await expect(submit).toBeEnabled();

  await form.getByRole('button', { name: 'Cancel' }).click();
  await expect(page.locator('#feedback-shell')).toBeHidden();
  await expect(page.locator('#app')).toBeVisible();
});
