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

test('consent banner offers two sharing buttons and saves a decision to decline', async ({ page }) => {
  let status = undecided;
  await page.route('**/api/admin/telemetry/consent', route => {
    expect(route.request().postDataJSON()).toEqual({ consent: 'disable' });
    status = { ...undecided, state: 'disabled', show_banner: false };
    return route.fulfill({ json: { status } });
  });
  await page.route('**/api/admin/telemetry?banner=1', route => route.fulfill({ json: { status } }));
  await openAdmin(page);
  const banner = page.locator('[data-telemetry-banner="local"]');
  await expect(banner).toBeVisible();
  await expect(banner.getByRole('heading', { name: 'Help improve Tiller Router' })).toBeVisible();
  await expect(banner).toContainText('never include prompts, completions, API keys, request contents or personal account information');
  const count = banner.getByRole('button', { name: 'Count my install' });
  const metadata = banner.getByRole('button', { name: 'Share usage metadata' });
  await expect(count).toBeVisible();
  await expect(metadata).toBeVisible();
  await expect(banner.locator('.telemetry-banner-actions .btn')).toHaveCount(2);
  expect(await count.getAttribute('class')).toBe(await metadata.getAttribute('class'));

  await banner.getByRole('button', { name: 'Don’t share data' }).click();
  await expect(banner).toBeHidden();
  const refreshed = page.waitForResponse('**/api/admin/telemetry?banner=1');
  await page.reload();
  expect((await (await refreshed).json()).status.state).toBe('disabled');
  await expect(banner).toBeHidden();
});

test('consent banner previews what each option sends before consent', async ({ page }) => {
  const previews = {
    count: { consent_level: 1, environment: 'self-hosted' },
    metadata: { consent_level: 2, environment: 'self-hosted', metrics: { requests_total: 0 } },
  };
  await page.route('**/api/admin/telemetry?banner=1', route => route.fulfill({ json: { status: undecided, previews } }));
  await openAdmin(page);
  const banner = page.locator('[data-telemetry-banner="local"]');
  await expect(banner).toBeVisible();
  await banner.getByText('Preview what each option sends').click();
  await expect(banner.locator('[data-telemetry-preview="count"]')).toContainText('"consent_level": 1');
  await expect(banner.locator('[data-telemetry-preview="count"]')).not.toContainText('requests_total');
  await expect(banner.locator('[data-telemetry-preview="metadata"]')).toContainText('"requests_total"');
});

test('Keep disabled in telemetry settings records the decision on the server', async ({ page }) => {
  let shown = true;
  await page.route('**/api/admin/telemetry?banner=1', route => route.fulfill({ json: { status: { ...undecided, show_banner: shown } } }));
  await openAdmin(page);
  const banner = page.locator('[data-telemetry-banner="local"]');
  await expect(banner).toBeVisible();
  await page.locator('a[data-view="settings"]').first().click();
  await page.locator('[data-settings-tab="privacy"]').click();
  const settings = page.locator('#settings-panel-privacy');
  await expect(settings).toBeVisible();
  const consent = page.waitForResponse(r => r.url().endsWith('/api/admin/telemetry/consent') && r.request().method() === 'POST');
  shown = false;
  await settings.getByRole('button', { name: 'Keep disabled' }).click();
  const response = await consent;
  expect(response.status()).toBe(200);
  expect((await response.json()).status.state).toBe('disabled');
  await expect(banner).toBeHidden();
});

for (const [label, consent, level] of [['Count my install', 'count', 1], ['Share usage metadata', 'metadata', 2]]) {
  test(`${label} saves consent and hides the banner quietly`, async ({ page }) => {
    await page.route('**/api/admin/telemetry?banner=1', route => route.fulfill({ json: { status: undecided } }));
    await page.route('**/api/admin/telemetry/consent', route => {
      expect(route.request().postDataJSON()).toEqual({ consent });
      return route.fulfill({ json: { status: { ...undecided, state: 'enabled', level, show_banner: false } } });
    });
    await openAdmin(page);
    const banner = page.locator('[data-telemetry-banner="local"]');
    await banner.getByRole('button', { name: label }).click();
    await expect(banner).toBeHidden();
    await expect(page.locator('#flash')).toBeHidden();
  });
}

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
  const countPreview = panel.locator('[data-telemetry-preview="count"]');
  const preview = panel.locator('[data-telemetry-preview="metadata"]');
  await expect(countPreview).toContainText('"consent_level": 1');
  await expect(countPreview).not.toContainText('"requests_total"');
  await expect(preview).toContainText('"consent_level": 2');
  await expect(preview).toContainText('"session_id": "00000000000000000000000000000000"');
  await expect(preview).toContainText('"requests_total"');
  await expect(panel.getByRole('button', { name: 'Count my install' })).toBeVisible();
  await panel.getByText('Withdrawing consent and privacy policies', { exact: true }).click();
  await expect(panel.getByRole('link', { name: 'QuollCall privacy and retention' })).toBeVisible();
});

test('feedback form keeps the message on failure and blocks duplicate submits', async ({ page }) => {
  await openAdmin(page);
  await page.locator('a[data-view="settings"]').first().click();
  await page.locator('[data-settings-tab="privacy"]').click();
  const privacy = page.locator('#settings-panel-privacy');
  await expect(privacy).toBeVisible();
  const opener = page.locator('#open-feedback');
  await opener.click();
  const dialog = page.getByRole('dialog', { name: 'Feedback' });
  await expect(dialog).toBeVisible();
  await expect(privacy).toBeVisible();
  const form = page.locator('#feedback-form');
  await expect(form).toBeVisible();
  await expect(form.locator('select[name="feedback_type"] option')).toHaveText(['General feedback', 'Feature request', 'Bug report']);
  await expect(form.getByLabel('Include basic technical information about your install - no personal or content')).toBeChecked();
  await expect(dialog.getByRole('link', { name: 'What gets sent with feedback?' })).toHaveAttribute('href', /TELEMETRY\.md#feedback$/);
  await expect(page.locator('#feedback-context-fields')).toContainText('exactly these fields');
  await expect(page.locator('#feedback-context-fields')).toContainText('platform');
  await expect(form.locator('input[name="feedback_reply_email"]')).toHaveValue('');
  await expect(dialog.getByRole('link', { name: 'email us' })).toHaveAttribute('href', 'mailto:tiller-router@hgolabs.com');
  await expect(dialog.getByRole('link', { name: 'open an issue on GitHub' })).toBeVisible();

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
  await page.keyboard.press('Escape');
  await expect(dialog).toBeVisible();
  await submit.click({ force: true }).catch(() => {});
  release();
  await expect(dialog.getByRole('status')).toHaveText('Thanks, your feedback was sent.');
  await expect(form).toBeHidden();
  expect(posts).toBe(1);
  expect(sent).toEqual({ type: 'bug', subject: 'Browser test', message: 'Something broke', reply_email: '', include_context: true });
  const close = dialog.getByRole('button', { name: 'Close' });
  await expect(close).toBeFocused();
  await close.click();
  await expect(dialog).toBeHidden();
  await expect(opener).toBeFocused();
  await expect(privacy).toBeVisible();
  await expect(page).toHaveURL(/#settings\/privacy$/);

  await opener.click();
  await expect(form).toBeVisible();
  await expect(form.locator('textarea[name="feedback_message"]')).toHaveValue('');
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await expect(opener).toBeFocused();
});

test('phone users can open and close feedback from Settings', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 720 });
  await openAdmin(page);
  await page.locator('.nav-quick a[data-view="settings"]').click();
  const opener = page.locator('#open-feedback-mobile');
  await opener.click();
  const dialog = page.getByRole('dialog', { name: 'Feedback' });
  await expect(dialog.getByRole('button', { name: 'Submit feedback' })).toBeVisible();
  const bounds = await dialog.boundingBox();
  expect(bounds.x).toBeGreaterThanOrEqual(0);
  expect(bounds.x + bounds.width).toBeLessThanOrEqual(390);
  expect(bounds.y + bounds.height).toBeLessThanOrEqual(720);
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog).toBeHidden();
  await expect(opener).toBeFocused();
  await expect(page).toHaveURL(/#settings$/);
});
