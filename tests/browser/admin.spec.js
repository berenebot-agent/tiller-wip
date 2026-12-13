const { test, expect } = require('@playwright/test');
const {
  ADMIN_USER, ADMIN_PASS, MOCK_BASE, MOCK_CONTROL_BASE,
  openAdmin, adminCsrf, createProvider, createClient, seedClient, seedProvider,
  mockAddModel, mockRemoveModel, refreshProviderApi
} = require('./helpers');

test('admin login, responsive navigation, one-time secret, and system view', async ({ browser }) => {
  // Explicitly test the login UI: create an unauthenticated context so the
  // test genuinely exercises login (the global storageState is bypassed).
  const { context, page } = await require('./helpers').loginFresh(browser);
  try {
  await page.setViewportSize({ width: 780, height: 700 });
  await expect(page.getByRole('heading', { name: 'Clients', exact: true })).toBeVisible();
  await expect(page.locator('.brand-mark')).toBeVisible();

  await page.locator('#add-client').click();
  await page.getByLabel('Client name').fill('Container browser client');
  await page.getByLabel('Description').fill('Disposable Playwright workflow');
  await page.locator('select[name="type"]').selectOption('catalogue');
  // Choose catalogue access explicitly. The default ("Custom") opens the
  // Manage models dialog once the key is revealed, which covers the nav and
  // is not what this test covers. "All models" grants access with no extra dialog.
  await page.locator('select[name="catalogue_access"]').selectOption('all');
  await page.getByRole('button', { name: 'Create & show key' }).click();

  const secret = page.locator('#secret-value');
  await expect(secret).toHaveText(/^sk-tr-[A-Za-z0-9_-]{12}\.[A-Za-z0-9_-]{43}$/);
  const expectedSecret = (await secret.textContent()).trim();
  // 127.0.0.1 is a secure-context loopback origin, so the native Copy button
  // must be visible (not hidden) and must actually land the secret on the
  // OS clipboard — not just claim it.
  await expect(page.locator('#copy-secret')).toBeVisible();
  await page.locator('#copy-secret').click();
  await expect(page.locator('#copy-state')).toHaveText('Copied to clipboard.');
  // Regression: the API Base URL label and its status line must share the
  // dialog content column with the key block (they once hung ~22px left).
  const keyBox = await page.locator('#secret-dialog .secret-box').first().boundingBox();
  const labelBox = await page.locator('#secret-base-url-label').boundingBox();
  expect(Math.abs(labelBox.x - keyBox.x)).toBeLessThan(1);
  await expect.poll(
    () => page.evaluate(() => navigator.clipboard.readText()),
    { timeout: 3000 }
  ).toBe(expectedSecret);
  await page.getByRole('button', { name: 'I have stored the key' }).click();
  await expect(secret).toHaveText('');
  await expect(page.locator('#clients-body tr.group-row')).toHaveCount(1);
  await expect(page.locator('#clients-body tr.group-toggle')).toHaveCount(1);

await page.locator('#nav-quick').getByRole('link', { name: 'Settings' }).click();
  await expect(page.locator('#open-feedback')).toBeVisible();
  await expect(page.locator('#fallback-form input[name="fallback_timeout_seconds"]')).toHaveValue('60');
  await expect(page.locator('#fallback-form')).toContainText('at least 60 seconds');
  await page.locator('[data-settings-tab="data"]').click();
  await expect(page.locator('.backup-warning')).toContainText('encrypted provider credentials');

await page.setViewportSize({ width: 1440, height: 900 });
await expect(page.locator('#nav-quick')).toBeHidden();
await expect(page.locator('#nav-links')).toBeVisible();
expect(await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)).toBe(false);
  } finally {
    await context.close();
  }
});

test('insecure origin (plain HTTP): one-time-secret hides the Copy button and selects the key', async ({ browser }) => {
  // Over plain HTTP on a LAN IP the browser will not honour a silent clipboard
  // write, so the UI must NOT claim "Copied". Instead it must hide the Copy
  // button, highlight the key for the user's own Ctrl/Cmd+C gesture, and say
  // so. Model that insecure context here by faking isSecureContext=false and
  // removing the clipboard API before any page script runs. Uses an
  // unauthenticated context (init scripts must run before page load).
  const context = await browser.newContext({ storageState: undefined, baseURL: process.env.TILLER_BROWSER_BASE_URL });
  const page = await context.newPage();
  try {
  await page.addInitScript(() => {
    Object.defineProperty(window, 'isSecureContext', { value: false, configurable: true });
    try { Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true }); } catch {}
  });
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'Tiller Router' })).toBeVisible();
  await page.locator('#login-form').getByLabel('Tiller username').fill(ADMIN_USER);
  // Scope to the login form: the reset form's "New password" label also
  // substring-matches getByLabel('Password') in strict mode.
  await page.locator('#login-form').getByLabel('Password').fill(ADMIN_PASS);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('heading', { name: 'Clients', exact: true })).toBeVisible();
  await page.locator('#add-client').click();
  await page.getByLabel('Client name').fill('Insecure copy client');
  await page.getByLabel('Description').fill('Confirms the Copy button is hidden on plain HTTP');
  await page.locator('select[name="type"]').selectOption('catalogue');
  await page.getByRole('button', { name: 'Create & show key' }).click();

  const secret = page.locator('#secret-value');
  await expect(secret).toHaveText(/^sk-tr-[A-Za-z0-9_-]{12}\.[A-Za-z0-9_-]{43}$/);
  // Copy button must be hidden (it cannot work on plain HTTP)…
  await expect(page.locator('#copy-secret')).toBeHidden();
  // …and the state must instruct a manual Ctrl/Cmd+C rather than claim a copy.
  await expect(page.locator('#copy-state')).toHaveText('Key selected — press Ctrl/Cmd+C to copy it.');
  await page.getByRole('button', { name: 'I have stored the key' }).click();
  } finally {
    await context.close();
  }
});

test('mobile: Client Keys renders as cards with expandable detail and working actions', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);
  const providerName = 'mobile-cards';
  const clientName = 'mobile-cards-client';
  await seedProvider(providerName);
  await seedClient(clientName);
  // Reload so the freshly created client appears in the (default) Client Keys view.
  await page.reload();

  // Lands on Client Keys by default.
  await expect(page.getByRole('heading', { name: 'Clients', exact: true })).toBeVisible();
  // Card list is shown; the wide table is hidden on mobile.
  await expect(page.locator('#clients-cards')).toBeVisible();
  await expect(page.locator('.clients-table-shell')).toBeHidden();

  const card = page.locator('.client-card', { hasText: clientName });
  await expect(card).toBeVisible();
  await expect(card.locator('.client-card-name')).toHaveText(clientName);
  await expect(card.locator('.client-card-detail')).toBeHidden();

  // Tap the card to expand the in-place detail.
  await card.locator('.client-card-head').click();
  const detail = card.locator('.client-card-detail');
  await expect(detail).toBeVisible();
  // Vertical fields are present.
  for (const label of ['Description', 'Fingerprint', 'Created', 'Type', 'Route']) {
    await expect(detail.getByText(label)).toBeVisible();
  }
  // Actions are present.
  for (const action of ['Activity', 'Rotate', 'Settings', 'Delete']) {
    await expect(detail.getByRole('button', { name: action })).toBeVisible();
  }

  // Tapping an action opens the dialog.
  await detail.getByRole('button', { name: 'Activity' }).click();
  await expect(page.locator('#activity-dialog')).toBeVisible();
  await page.getByRole('button', { name: 'Done' }).click();
  await expect(page.locator('#activity-dialog')).toBeHidden();

// A Catalogue key's card opens catalogue permissions via its quick action;
// the permissions dialog renders with its filter cleared.
await card.locator('.client-card-quick-actions').getByRole('button', { name: 'Manage permissions' }).click();
  await expect(page.locator('#permissions-dialog')).toBeVisible();
  await expect(page.locator('#permission-search')).toHaveValue('');
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(page.locator('#permissions-dialog')).toBeHidden();
});

test('mobile: Single-key card route summary and Settings entry point', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);
  const providerName = 'mobile-single';
  const clientName = 'mobile-single-client';
  const provider = await seedProvider(providerName);
  const modelsResponse = await page.request.get(`/api/admin/providers/${provider.id}/models`);
  const real = (await modelsResponse.json()).data.find(model => model.upstream_model_id === 'mock-model');
  expect(real).toBeTruthy();

  const createRes = await page.request.post('/api/admin/client-keys', {
    headers: { 'X-CSRF-Token': csrf },
    data: { name: clientName, type: 'single', single_model_name: 'main', single_target_type: 'real', single_target_id: real.id }
  });
  expect(createRes.status()).toBe(201);
  const secret = (await createRes.json()).secret;

  // Create the alternative virtual target BEFORE opening the quick picker: the
  // combobox options are built from state when the dialog mounts. The model
  // name is deliberately unique so it can't match other tests' searches.
  const models = (await modelsResponse.json()).data;
  const groupResponse = await page.request.post('/api/admin/virtual-groups', { headers: { 'X-CSRF-Token': csrf }, data: { name: 'zzz-msf-vg' } });
  expect(groupResponse.status()).toBe(201);
  const group = await groupResponse.json();
  const virtualResponse = await page.request.post('/api/admin/virtual-models', { headers: { 'X-CSRF-Token': csrf }, data: { group_id: group.id, name: 'msf-alt', target_provider_id: provider.id, target_model_id: models.find(model => model.upstream_model_id === 'mock-model')?.id || models[0].id } });
  expect(virtualResponse.status()).toBe(201);

  await page.reload();
  const card = page.locator('.client-card', { hasText: clientName });
  await expect(card).toBeVisible();

  // The collapsed card and expanded detail show the current route target.
  await card.locator('.client-card-head').click();
  const detail = card.locator('.client-card-detail');
  await expect(detail).toBeVisible();
  await expect(detail.locator('.client-card-route')).toContainText(`${providerName}/mock-model`);

  // "Change route" opens the target-only quick picker — not the full client
  // Settings dialog. On mobile it renders as a bottom sheet.
  await card.locator('.client-card-quick-actions').getByRole('button', { name: 'Change route' }).click();
  const dialog = page.locator('#form-dialog');
  await expect(dialog).toBeVisible();
  await expect(page.locator('#dialog-title')).toHaveText(`Route · ${clientName}`);
  // Only the target field: no client-name, model-name, or type fields. Asserted
  // by the absence of those inputs rather than by the dialog's CSS class, so a
  // restyle cannot fail the test for no user-visible reason.
  await expect(dialog.locator('[name="name"]')).toHaveCount(0);
  await expect(dialog.locator('[name="single_model_name"]')).toHaveCount(0);
  await expect(dialog.locator('[name="type"]')).toHaveCount(0);
  const routeInput = dialog.locator('[data-single-target] input[type="text"]');
  // Starts empty and focused so the user can type ahead from the first
  // keystroke, like the desktop inline route box.
  await expect(routeInput).toHaveValue('');
  await expect(routeInput).toBeFocused();

  // Click opens the full option list; pick the virtual target created earlier.
  await routeInput.click();
  await page.getByRole('option', { name: 'Virtual · zzz-msf-vg/msf-alt' }).click();
  await expect(routeInput).toHaveValue('Virtual · zzz-msf-vg/msf-alt');
  await dialog.getByRole('button', { name: 'Apply route' }).click();
  await expect(dialog).toBeHidden();

  // The card re-renders with the new target; the server binding actually changed.
  const refreshedCard = page.locator('.client-card', { hasText: clientName });
  // The accordion restarts collapsed after the re-render, so expand it again.
  await refreshedCard.locator('.client-card-head').click();
  const refreshedDetail = refreshedCard.locator('.client-card-detail');
  await expect(refreshedDetail).toBeVisible();
  await expect(refreshedDetail.locator('.client-card-route')).toContainText('zzz-msf-vg/msf-alt');
  const catalogueResponse = await page.request.get('/v1/models', { headers: { Authorization: `Bearer ${secret}` } });
  expect(catalogueResponse.status()).toBe(200);
  expect((await catalogueResponse.json()).data.map(model => model.id)).toEqual(['main']);

  // "Settings" in the actions row still opens the full client Settings dialog.
  await refreshedDetail.getByRole('button', { name: 'Settings', exact: true }).click();
  await expect(page.locator('#form-dialog').getByLabel('Client-facing model name')).toHaveValue('main');
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(page.locator('#form-dialog')).toBeHidden();
});

test('logging storage shows cached sizes while refreshing and confirms a scoped clear', async ({ page }) => {
  const sizes = { total_bytes: 8192, error_body_bytes: 1536, message_body_bytes: 4096, other_bytes: 2560, has_activity: true };
  const cleared = [];
  const cachedAt = new Date(Date.now() - 12 * 60_000).toISOString();
  let releaseRefresh;
  const pendingRefresh = new Promise(resolve => { releaseRefresh = resolve; });
  let failRefresh = false;
  await page.route(/\/api\/admin\/activity\/storage\?cached=1$/, route => route.fulfill({
    json: { ...sizes, calculated_at: cachedAt },
  }));
  await page.route('**/api/admin/activity/storage', async route => {
    await pendingRefresh;
    if (failRefresh) {
      await route.fulfill({ status: 500, json: { error: { message: 'Could not load Activity storage.' } } });
      return;
    }
    await route.fulfill({ json: { ...sizes, calculated_at: new Date().toISOString() } });
  });
  await page.route('**/api/admin/activity/storage/*', async route => {
    cleared.push([route.request().method(), new URL(route.request().url()).pathname]);
    sizes.error_body_bytes = 0;
    sizes.other_bytes = 4096;
    await route.fulfill({ status: 204 });
  });
  await openAdmin(page);
  await page.getByRole('link', { name: 'Settings' }).click();
  await page.getByRole('tab', { name: 'Logging' }).click();
  const status = page.locator('#activity-storage-status');
  const spinner = page.locator('.log-storage-spinner');
  try {
    await expect(page.locator('[data-log-size="total"]')).toHaveText('8 KiB');
    await expect(page.locator('[data-log-size="errors"]')).toHaveText('1.5 KiB');
    await expect(page.locator('[data-log-size="messages"]')).toHaveText('4 KiB');
    await expect(page.locator('[data-log-size="other"]')).toHaveText('2.5 KiB');
    await expect(status).toHaveText('12 minutes ago · Updating…');
    await expect(spinner).toBeVisible();
  } finally {
    releaseRefresh();
  }
  await expect(status).toHaveText('Updated just now');
  await expect(spinner).toBeHidden();

  const clearErrors = page.locator('#settings-form').getByRole('button', { name: 'Clear detailed error bodies' });
  const confirmation = page.locator('#confirm-dialog');
  await clearErrors.click();
  await expect(confirmation).toContainText('including fallback attempts');
  await confirmation.getByRole('button', { name: 'Cancel' }).click();
  await expect(confirmation).toBeHidden();
  expect(cleared).toEqual([]);

  await clearErrors.click();
  await confirmation.getByRole('button', { name: 'Clear detailed error bodies' }).click();
  await expect(page.locator('[data-log-size="errors"]')).toHaveText('0 B');
  await expect(clearErrors).toBeDisabled();
  await expect(page.locator('[data-log-size="messages"]')).toHaveText('4 KiB');
  await expect(page.locator('[data-log-size="other"]')).toHaveText('4 KiB');
  expect(cleared).toEqual([['DELETE', '/api/admin/activity/storage/errors']]);

  failRefresh = true;
  await page.getByRole('tab', { name: 'Routing' }).click();
  await page.getByRole('tab', { name: 'Logging' }).click();
  await expect(page.locator('#activity-storage-error')).toHaveText('Could not load Activity storage.');
  await expect(page.locator('[data-log-size="total"]')).toHaveText('8 KiB');
  await expect(status).toHaveText('Updated 12 minutes ago');
  await expect(spinner).toBeHidden();
});

test('logging storage still calculates when the server has no cached snapshot', async ({ page }) => {
  const sizes = { total_bytes: 8192, error_body_bytes: 1536, message_body_bytes: 4096, other_bytes: 2560, has_activity: true };
  let fresh = 0;
  await page.route(/\/api\/admin\/activity\/storage\?cached=1$/, route => route.fulfill({ status: 204 }));
  await page.route('**/api/admin/activity/storage', route => {
    fresh++;
    return route.fulfill({ json: { ...sizes, calculated_at: new Date().toISOString() } });
  });
  await openAdmin(page);
  await page.getByRole('link', { name: 'Settings' }).click();
  await page.getByRole('tab', { name: 'Logging' }).click();
  await expect(page.locator('[data-log-size="total"]')).toHaveText('8 KiB');
  await expect(page.locator('#activity-storage-status')).toHaveText('Updated just now');
  await expect(page.locator('#activity-storage-error')).toHaveText('');
  expect(fresh).toBe(1);
});

test('switch-activation waits for a completed mouse click and accepts keyboard activation', async ({ page }) => {
  await openAdmin(page);
  await page.getByRole('link', { name: 'Settings' }).click();
  await page.getByRole('tab', { name: 'Logging' }).click();
  const toggle = page.getByRole('checkbox', { name: 'Detailed error logging' });
  await expect(toggle).not.toBeChecked();
  const saves = [];
  await page.route('**/api/admin/settings', async route => {
    if (route.request().method() !== 'PUT') return route.continue();
    saves.push(route.request().postDataJSON().log_error_bodies);
    await route.fulfill({ status: 204 });
  });
  const bounds = await toggle.boundingBox();
  const left = bounds.width / 4;
  const right = 3 * left;
  const middle = bounds.height / 2;
  await page.mouse.move(bounds.x + right, bounds.y + middle);
  await page.mouse.down();
  await page.mouse.move(bounds.x - 30, bounds.y + middle);
  await page.mouse.up();
  await expect(toggle).not.toBeChecked();

  await toggle.press('Space');
  await expect(toggle).toBeChecked();
  await expect.poll(() => saves).toEqual([true]);

  await toggle.click({ position: { x: right, y: middle } });
  await expect(toggle).toBeChecked();
  await toggle.click({ position: { x: left, y: middle } });
  await expect(toggle).not.toBeChecked();
  await expect.poll(() => saves).toEqual([true, false]);
});

test.describe('switch-activation on a touch viewport', () => {
  test.use({ hasTouch: true, viewport: { width: 390, height: 844 } });

  test('either half toggles model permission', async ({ page }) => {
    await seedProvider('touch-permission');
    await seedClient('touch-permission-client');
    await openAdmin(page);
    const card = page.locator('.client-card', { hasText: 'touch-permission-client' });
    await card.getByRole('button', { name: 'Manage permissions' }).tap();
    const toggle = page.getByRole('checkbox', { name: 'Enable touch-permission/mock-model' });
    await expect(toggle).not.toBeChecked();
    const bounds = await toggle.boundingBox();
    await toggle.tap({ position: { x: bounds.width / 4, y: bounds.height / 2 } });
    await expect(toggle).toBeChecked();
    await toggle.tap({ position: { x: bounds.width * 3 / 4, y: bounds.height / 2 } });
    await expect(toggle).not.toBeChecked();
  });
});

test('permission edits survive filtering, and cancel/save semantics hold', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);

  const providerName = 'browser-perm';
  const modelId = `${providerName}/mock-model`;
  const clientName = 'browser-perm-client';
  await seedProvider(providerName);
  await seedClient(clientName);

  await page.getByRole('link', { name: 'Clients' }).click();
  const clientRow = page.locator('#clients-body tr', { hasText: clientName });
  await expect(clientRow).toBeVisible();

  const openPermissions = async () => {
    await clientRow.getByRole('button', { name: `Manage models for ${clientName}` }).click();
    await expect(page.locator('#permissions-dialog')).toBeVisible();
  };
  const modelCheckbox = page.getByLabel(`Enable ${modelId}`);
  const feederCheckbox = page.locator('.permission-group', { hasText: providerName }).locator('input[data-group-id]');

  // 1. Open, toggle a model and the group feeder.
  await openPermissions();
  await expect(modelCheckbox).toBeVisible();
  await modelCheckbox.check();
  await feederCheckbox.check();
  await expect(modelCheckbox).toBeChecked();
  await expect(feederCheckbox).toBeChecked();

  // 2. Filter so the changed model disappears.
  await page.locator('#permission-search').fill('zzz-no-match');
  await expect(modelCheckbox).toBeHidden();

  // 3. Clear the filter; both unsaved changes must remain.
  await page.locator('#permission-search').fill('');
  await expect(modelCheckbox).toBeVisible();
  await expect(modelCheckbox).toBeChecked();
  await expect(feederCheckbox).toBeChecked();

  // 4. Cancel discards; reopening reloads from the API (both back to OFF).
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(page.locator('#permissions-dialog')).toBeHidden();
  await openPermissions();
  await expect(modelCheckbox).not.toBeChecked();
  await expect(feederCheckbox).not.toBeChecked();

  // 5. Repeat, save, reopen, and verify persistence.
  await modelCheckbox.check();
  await feederCheckbox.check();
  await page.getByRole('button', { name: 'Save catalogue' }).click();
  await expect(page.locator('#permissions-dialog')).toBeHidden();
  await openPermissions();
  await expect(modelCheckbox).toBeChecked();
  await expect(feederCheckbox).toBeChecked();
});

test('Single key creation, response identity, rename warning, and inline route switching', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);
  const providerName = 'single-ui';
  const clientName = 'single-ui-client';
  const provider = await seedProvider(providerName);
  const modelsResponse = await page.request.get(`/api/admin/providers/${provider.id}/models`);
  expect(modelsResponse.ok()).toBeTruthy();
  const models = (await modelsResponse.json()).data;
  const real = models.find(model => model.upstream_model_id === 'mock-model');
  expect(real).toBeTruthy();

  const groupResponse = await page.request.post('/api/admin/virtual-groups', { headers: { 'X-CSRF-Token': csrf }, data: { name: 'single-ui-vg' } });
  expect(groupResponse.status()).toBe(201);
  const group = await groupResponse.json();
  const virtualResponse = await page.request.post('/api/admin/virtual-models', { headers: { 'X-CSRF-Token': csrf }, data: { group_id: group.id, name: 'coding', target_provider_id: provider.id, target_model_id: real.id } });
  expect(virtualResponse.status()).toBe(201);

  await page.getByRole('link', { name: 'Clients' }).click();
  await page.locator('#add-client').click();
  await page.getByLabel('Client name').fill(clientName);
  await page.locator('#form-dialog select[name="type"]').selectOption('single');
  await expect(page.locator('#form-dialog').getByLabel('Client-facing model name')).toHaveValue('main');
  const createTarget = page.locator('[data-single-target] input[type="text"]');
  await createTarget.click();
  await page.getByRole('option', { name: `Real · ${providerName}/mock-model` }).click();
  await expect(page.locator('[name="single_target"]')).toHaveValue(/^real:/);
  await page.getByRole('button', { name: 'Create & show key' }).click();
  await page.waitForTimeout(300);
  expect(await page.locator('#dialog-error').textContent()).toBe('');
  const secretValue = page.locator('#secret-value');
  await expect(secretValue).toHaveText(/^sk-tr-/);
  const secret = await secretValue.textContent();
  await page.getByRole('button', { name: 'I have stored the key' }).click();

  const row = page.locator('#clients-body tr', { hasText: clientName });
  await expect(row.locator('[data-inline-route] input[type="text"]')).toHaveValue(`Real · ${providerName}/mock-model`);
  const response = await page.request.post('/v1/chat/completions', { headers: { Authorization: `Bearer ${secret}` }, data: { model: 'ignored-typo', messages: [] } });
  expect(response.status()).toBe(200);
  expect((await response.json()).model).toBe('main');

  await row.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.locator('#form-dialog').getByLabel('Client-facing model name').fill('coding');
  await expect(page.locator('[data-single-confirm]')).toBeVisible();
  await page.getByRole('button', { name: 'Save client' }).click();
  await expect(page.locator('#dialog-error')).toContainText('Confirm the breaking change');
  await page.locator('[name="confirm_model_name_change"]').check();
  await page.getByRole('button', { name: 'Save client' }).click();
  await expect(page.locator('#form-dialog')).toBeHidden();

  const refreshedRow = page.locator('#clients-body tr', { hasText: clientName });
  const inlineRoute = refreshedRow.locator('[data-inline-route] input[type="text"]');
  await inlineRoute.click();
  await page.getByRole('option', { name: 'Virtual · single-ui-vg/coding' }).click();
  await expect(inlineRoute).toHaveValue('Virtual · single-ui-vg/coding');
  await refreshedRow.getByRole('button', { name: 'Apply new route' }).click();
  await expect(refreshedRow.locator('[data-inline-route] input[type="text"]')).toHaveValue('Virtual · single-ui-vg/coding');
  const catalogueResponse = await page.request.get('/v1/models', { headers: { Authorization: `Bearer ${secret}` } });
  expect(catalogueResponse.status()).toBe(200);
  expect((await catalogueResponse.json()).data.map(model => model.id)).toEqual(['coding']);

  // Cleanup: remove this client's logged request so later global-activity
  // pagination tests see a clean baseline.
  const listRes = await page.request.get(`/api/admin/client-keys?search=${clientName}`);
  const found = (await listRes.json()).data.find(c => c.name === clientName);
  if (found) await page.request.delete(`/api/admin/client-keys/${found.id}/activity`, { headers: { 'X-CSRF-Token': csrf } });
});

test('single-route inline picker: typeahead selects and tick applies', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);
  const providerName = 'enter-save';
  const clientName = 'enter-save-client';
  const provider = await seedProvider(providerName);
  const modelsResponse = await page.request.get(`/api/admin/providers/${provider.id}/models`);
  expect(modelsResponse.ok()).toBeTruthy();
  const models = (await modelsResponse.json()).data;
  const real = models.find(model => model.upstream_model_id === 'mock-model');
  expect(real).toBeTruthy();

  const groupResponse = await page.request.post('/api/admin/virtual-groups', { headers: { 'X-CSRF-Token': csrf }, data: { name: 'enter-save-vg' } });
  expect(groupResponse.status()).toBe(201);
  const group = await groupResponse.json();
  const virtualResponse = await page.request.post('/api/admin/virtual-models', { headers: { 'X-CSRF-Token': csrf }, data: { group_id: group.id, name: 'coding', target_provider_id: provider.id, target_model_id: real.id } });
  expect(virtualResponse.status()).toBe(201);

  // Create a single client bound to the real model.
  const createRes = await page.request.post('/api/admin/client-keys', {
    headers: { 'X-CSRF-Token': csrf },
    data: { name: clientName, type: 'single', single_model_name: 'main', single_target_type: 'real', single_target_id: real.id }
  });
  expect(createRes.status()).toBe(201);

  await page.getByRole('link', { name: 'Clients' }).click();
  const row = page.locator('#clients-body tr', { hasText: clientName });
  await expect(row).toBeVisible();

  // The inline route field shows the current real target.
  const inlineRoute = row.locator('[data-inline-route] input[type="text"]');
  await expect(inlineRoute).toHaveValue(`Real · ${providerName}/mock-model`);

  // Clicking focuses and blanks the pre-filled label so the first keystroke filters.
  await inlineRoute.click();
  await expect(inlineRoute).toHaveValue('');

  // Type to filter from the first character, press Enter to select the virtual model.
  await inlineRoute.pressSequentially('coding');
  await inlineRoute.press('Enter');
  await expect(inlineRoute).toHaveValue('Virtual · enter-save-vg/coding');

  // Apply via the green tick; the row re-renders to the new target.
  await row.getByRole('button', { name: 'Apply new route' }).click();
  await expect(row.locator('[data-inline-route] input[type="text"]')).toHaveValue('Virtual · enter-save-vg/coding');
});

test('single-route inline picker: red X cancels without saving', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);
  const providerName = 'cancel-route';
  const clientName = 'cancel-route-client';
  const provider = await seedProvider(providerName);
  const modelsResponse = await page.request.get(`/api/admin/providers/${provider.id}/models`);
  expect(modelsResponse.ok()).toBeTruthy();
  const models = (await modelsResponse.json()).data;
  const real = models.find(model => model.upstream_model_id === 'mock-model');
  expect(real).toBeTruthy();

  const groupResponse = await page.request.post('/api/admin/virtual-groups', { headers: { 'X-CSRF-Token': csrf }, data: { name: 'cancel-route-vg' } });
  expect(groupResponse.status()).toBe(201);
  const group = await groupResponse.json();
  const virtualResponse = await page.request.post('/api/admin/virtual-models', { headers: { 'X-CSRF-Token': csrf }, data: { group_id: group.id, name: 'coding', target_provider_id: provider.id, target_model_id: real.id } });
  expect(virtualResponse.status()).toBe(201);

  const createRes = await page.request.post('/api/admin/client-keys', {
    headers: { 'X-CSRF-Token': csrf },
    data: { name: clientName, type: 'single', single_model_name: 'main', single_target_type: 'real', single_target_id: real.id }
  });
  expect(createRes.status()).toBe(201);
  const secret = (await createRes.json()).secret;

  await page.getByRole('link', { name: 'Clients' }).click();
  const row = page.locator('#clients-body tr', { hasText: clientName });
  await expect(row).toBeVisible();
  const inlineRoute = row.locator('[data-inline-route] input[type="text"]');
  await expect(inlineRoute).toHaveValue(`Real · ${providerName}/mock-model`);

  // Select a new target, then cancel.
  await inlineRoute.click();
  await page.getByRole('option', { name: 'Virtual · cancel-route-vg/coding' }).click();
  await expect(inlineRoute).toHaveValue('Virtual · cancel-route-vg/coding');
  await row.getByRole('button', { name: 'Cancel route change' }).click();
  await expect(inlineRoute).toHaveValue(`Real · ${providerName}/mock-model`);

  // Verify the route was NOT changed via the API.
  const modelsRes = await page.request.get('/v1/models', { headers: { Authorization: `Bearer ${secret}` } });
  expect(modelsRes.status()).toBe(200);
  expect((await modelsRes.json()).data.map(m => m.id)).toEqual(['main']);
});

test('single-route inline picker: clicking away without selecting reverts to the saved route', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);
  const providerName = 'blur-revert';
  const clientName = 'blur-revert-client';
  const provider = await seedProvider(providerName);
  const modelsRes = await page.request.get(`/api/admin/providers/${provider.id}/models`);
  expect(modelsRes.ok()).toBeTruthy();
  const real = (await modelsRes.json()).data.find(m => m.upstream_model_id === 'mock-model');
  expect(real).toBeTruthy();

  const createRes = await page.request.post('/api/admin/client-keys', {
    headers: { 'X-CSRF-Token': csrf },
    data: { name: clientName, type: 'single', single_model_name: 'main', single_target_type: 'real', single_target_id: real.id }
  });
  expect(createRes.status()).toBe(201);

  await page.getByRole('link', { name: 'Clients' }).click();
  const row = page.locator('#clients-body tr', { hasText: clientName });
  await expect(row).toBeVisible();
  const inlineRoute = row.locator('[data-inline-route] input[type="text"]');
  await expect(inlineRoute).toHaveValue(`Real · ${providerName}/mock-model`);

  // Clicking focuses and blanks the field.
  await inlineRoute.click();
  await expect(inlineRoute).toHaveValue('');

  // Clicking away without selecting a model reverts to the saved route.
  await page.locator('#client-search').click();
  await expect(inlineRoute).toHaveValue(`Real · ${providerName}/mock-model`);
});

test('Settings dialog switches a client between catalogue and single', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);
  const providerName = 'settings-switch';
  const clientName = 'settings-switch-client';
  const provider = await seedProvider(providerName);
  const modelsResponse = await page.request.get(`/api/admin/providers/${provider.id}/models`);
  expect(modelsResponse.ok()).toBeTruthy();
  const models = (await modelsResponse.json()).data;
  const real = models.find(model => model.upstream_model_id === 'mock-model');
  expect(real).toBeTruthy();

  // Start with a catalogue client.
  const catRes = await page.request.post('/api/admin/client-keys', {
    headers: { 'X-CSRF-Token': csrf },
    data: { name: clientName, type: 'catalogue' }
  });
  expect(catRes.status()).toBe(201);

  await page.getByRole('link', { name: 'Clients' }).click();
  let row = page.locator('#clients-body tr', { hasText: clientName });
  await expect(row).toBeVisible();
  await expect(row.getByRole('button', { name: `Manage models for ${clientName}` })).toBeVisible();

  // Switch catalogue -> single via Settings and pick a target.
  await row.getByRole('button', { name: 'Settings', exact: true }).click();
  await expect(page.locator('#form-dialog')).toBeVisible();
  const settings = page.locator('#form-dialog');
  await settings.locator('[name="description"]').fill('Unsaved settings');
  await settings.locator('input[name="log_error_bodies"][value="always"]').check();
  await settings.locator('[data-open-catalogue]').click();
  await page.locator('#cancel-permissions').click();
  await expect(settings.locator('[name="description"]')).toHaveValue('Unsaved settings');
  await expect(settings.locator('input[name="log_error_bodies"][value="always"]')).toBeChecked();
  await settings.locator('[data-open-catalogue]').click();
  await page.locator('#save-permissions').click();
  await expect(page.locator('#permissions-dialog')).toBeHidden();
  await expect(settings.locator('[name="description"]')).toHaveValue('Unsaved settings');
  await page.locator('#form-dialog select[name="type"]').selectOption('single');
  await page.locator('[data-single-target] input[type="text"]').click();
  await page.getByRole('option', { name: `Real · ${providerName}/mock-model` }).click();
  await page.getByRole('button', { name: 'Save client' }).click();
  await expect(page.locator('#form-dialog')).toBeHidden();

  // The row now shows the inline Single route picker.
  row = page.locator('#clients-body tr', { hasText: clientName });
  await expect(row.locator('[data-inline-route] input[type="text"]')).toHaveValue(`Real · ${providerName}/mock-model`);

  // Switch single -> catalogue via Settings.
  await row.getByRole('button', { name: 'Settings', exact: true }).click();
  await expect(page.locator('#form-dialog')).toBeVisible();
  await page.locator('#form-dialog select[name="type"]').selectOption('catalogue');
  await page.getByRole('button', { name: 'Save client' }).click();
  await expect(page.locator('#form-dialog')).toBeHidden();

  // The row returns to the Manage models (catalogue) button.
  row = page.locator('#clients-body tr', { hasText: clientName });
  await expect(row.getByRole('button', { name: `Manage models for ${clientName}` })).toBeVisible();
  await expect(row.locator('[data-inline-route]')).toHaveCount(0);
});

test('permission bulk enable/disable applies only to current available models', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);

  const providerName = 'bulk-perm';
  const clientName = 'bulk-perm-client';
  const canonical = id => `${providerName}/${id}`;

  const provider = await createProvider(page, csrf, providerName);
  await seedClient(clientName);

  // Grow the mock upstream catalogue, then retire one model, so the provider
  // ends up with: mock-model (available), bulk-extra (available),
  // bulk-retired (retired/unavailable).
  await mockAddModel(page, 'bulk-extra');
  await mockAddModel(page, 'bulk-retired');
  await refreshProviderApi(page, csrf, provider.id);
  await mockRemoveModel(page, 'bulk-retired');
  await refreshProviderApi(page, csrf, provider.id);

  await page.getByRole('link', { name: 'Clients' }).click();
  const clientRow = page.locator('#clients-body tr', { hasText: clientName });
  await expect(clientRow).toBeVisible();

  const openPermissions = async () => {
    await clientRow.getByRole('button', { name: `Manage models for ${clientName}` }).click();
    await expect(page.locator('#permissions-dialog')).toBeVisible();
  };
  const model = id => page.getByLabel(`Enable ${canonical(id)}`);
  const feederCheckbox = page.locator('.permission-group', { hasText: providerName }).locator('input[data-group-id]');
  const enableAll = page.locator('#enable-all-permissions');
  const disableAll = page.locator('#disable-all-permissions');
  const search = page.locator('#permission-search');
  const cancel = page.getByRole('button', { name: 'Cancel', exact: true });
  const save = page.getByRole('button', { name: 'Save catalogue' });

  // 1. Enable all AVAILABLE models with no filter; retired and feeder untouched.
  await openPermissions();
  await expect(model('mock-model')).toBeVisible();
  await expect(model('bulk-extra')).toBeVisible();
  await expect(model('bulk-retired')).toBeVisible();
  await expect(feederCheckbox).not.toBeChecked();
  await enableAll.click();
  await expect(model('mock-model')).toBeChecked();
  await expect(model('bulk-extra')).toBeChecked();
  await expect(model('bulk-retired')).not.toBeChecked();
  await expect(feederCheckbox).not.toBeChecked();

  // 2. Per-group "Disable all" acts on the whole group regardless of the filter,
  //    disabling every AVAILABLE model while retired stays untouched.
  await search.fill('bulk-extra');
  await page.locator('.permission-group', { hasText: providerName }).getByRole('button', { name: 'Disable all' }).click();
  await expect(model('bulk-extra')).not.toBeChecked();
  await expect(model('mock-model')).not.toBeChecked();   // available but not matching filter
  await expect(model('bulk-retired')).not.toBeChecked(); // retired and not matching
  await search.fill('');
  await expect(model('bulk-extra')).not.toBeChecked();
  await expect(model('mock-model')).not.toBeChecked();

  // 2b. Per-group "Enable all" re-enables every AVAILABLE model in the group.
  await page.locator('.permission-group', { hasText: providerName }).getByRole('button', { name: 'Enable all' }).click();
  await expect(model('mock-model')).toBeChecked();
  await expect(model('bulk-extra')).toBeChecked();
  await expect(model('bulk-retired')).not.toBeChecked();

  // 3+5. Cancel discards bulk changes; reopening refetches (all back OFF).
  await cancel.click();
  await expect(page.locator('#permissions-dialog')).toBeHidden();
  await openPermissions();
  await expect(model('mock-model')).not.toBeChecked();
  await expect(model('bulk-extra')).not.toBeChecked();
  await expect(model('bulk-retired')).not.toBeChecked();

  // 6. Save persists bulk changes; retired models still untouched.
  await enableAll.click();
  await save.click();
  await expect(page.locator('#permissions-dialog')).toBeHidden();
  await openPermissions();
  await expect(model('mock-model')).toBeChecked();
  await expect(model('bulk-extra')).toBeChecked();
  await expect(model('bulk-retired')).not.toBeChecked();

  // 7. A newly discovered model follows the feeder, not any prior bulk action.
  await feederCheckbox.check();
  await save.click();
  await expect(page.locator('#permissions-dialog')).toBeHidden();
  await mockAddModel(page, 'bulk-new');
  await refreshProviderApi(page, csrf, provider.id);
  await openPermissions();
  await expect(model('bulk-new')).toBeChecked();   // feeder applied at discovery
  await expect(feederCheckbox).toBeChecked();      // feeder persisted

  // Cleanup: remove mock extras so unrelated later providers stay isolated.
  await cancel.click();
  await mockRemoveModel(page, 'bulk-extra');
  await mockRemoveModel(page, 'bulk-new');
});

test('reopening permissions clears the stale filter so bulk actions scope to all models', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);

  const providerName = 'reopen-perm';
  const clientName = 'reopen-perm-client';
  const canonical = id => `${providerName}/${id}`;

  const provider = await createProvider(page, csrf, providerName);
  await seedClient(clientName);

  // Two AVAILABLE models so a filter can hide a subset: mock-model and reopen-extra.
  await mockAddModel(page, 'reopen-extra');
  await refreshProviderApi(page, csrf, provider.id);

  await page.getByRole('link', { name: 'Clients' }).click();
  const clientRow = page.locator('#clients-body tr', { hasText: clientName });
  await expect(clientRow).toBeVisible();

  const openPermissions = async () => {
    await clientRow.getByRole('button', { name: `Manage models for ${clientName}` }).click();
    await expect(page.locator('#permissions-dialog')).toBeVisible();
  };
  const model = id => page.getByLabel(`Enable ${canonical(id)}`);
  const search = page.locator('#permission-search');
  const cancel = page.getByRole('button', { name: 'Cancel', exact: true });
  const enableAll = page.locator('#enable-all-permissions');

  // 1. Open, then filter so only one of the two available models shows.
  await openPermissions();
  await expect(model('mock-model')).toBeVisible();
  await expect(model('reopen-extra')).toBeVisible();
  await search.fill('reopen-extra');
  await expect(model('reopen-extra')).toBeVisible();
  await expect(model('mock-model')).toBeHidden();

  // 2. Close without saving, leaving the stale filter in the input.
  await cancel.click();
  await expect(page.locator('#permissions-dialog')).toBeHidden();

  // 3. Reopen: the search field must be cleared and ALL models rendered.
  await openPermissions();
  await expect(search).toHaveValue('');
  await expect(model('mock-model')).toBeVisible();
  await expect(model('reopen-extra')).toBeVisible();

  // 4. "Enable all" must now scope to the whole available set, including
  //    the model that the old filter had hidden.
  await enableAll.click();
  await expect(model('mock-model')).toBeChecked();
  await expect(model('reopen-extra')).toBeChecked();

  // Cleanup: remove the extra mock model so unrelated later providers stay isolated.
  await cancel.click();
  await mockRemoveModel(page, 'reopen-extra');
});

test('Manage models collapse: Real/Virtual sections and provider groups', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);

  const providerName = 'collapse-perm';
  const clientName = 'collapse-perm-client';
  const canonical = id => `${providerName}/${id}`;

  const provider = await seedProvider(providerName);
  await seedClient(clientName);

  // Create a virtual group + model so both the Real and Virtual sections render.
  const modelsResponse = await page.request.get(`/api/admin/providers/${provider.id}/models`);
  const models = (await modelsResponse.json()).data;
  const real = models.find(model => model.upstream_model_id === 'mock-model');
  expect(real).toBeTruthy();
  const groupResponse = await page.request.post('/api/admin/virtual-groups', { headers: { 'X-CSRF-Token': csrf }, data: { name: 'collapse-vg' } });
  expect(groupResponse.status()).toBe(201);
  const group = await groupResponse.json();
  const virtualResponse = await page.request.post('/api/admin/virtual-models', { headers: { 'X-CSRF-Token': csrf }, data: { group_id: group.id, name: 'coding', target_provider_id: provider.id, target_model_id: real.id } });
  expect(virtualResponse.status()).toBe(201);

  await page.getByRole('link', { name: 'Clients' }).click();
  const clientRow = page.locator('#clients-body tr', { hasText: clientName });
  await expect(clientRow).toBeVisible();

  const openPermissions = async () => {
    await clientRow.getByRole('button', { name: `Manage models for ${clientName}` }).click();
    await expect(page.locator('#permissions-dialog')).toBeVisible();
  };
  const realArrow = page.locator('[data-permission-section="real"]');
  const virtualArrow = page.locator('[data-permission-section="virtual"]');
  const realModel = page.getByLabel(`Enable ${canonical('mock-model')}`);
  const virtualModel = page.getByLabel('Enable collapse-vg/coding');
  const realGroupArrow = page.locator('.permission-group', { hasText: providerName }).locator('.permission-collapse');

  // 1. Both sections render and start expanded.
  await openPermissions();
  await expect(realArrow).toBeVisible();
  await expect(virtualArrow).toBeVisible();
  await expect(realArrow).toHaveAttribute('aria-expanded', 'true');
  await expect(virtualArrow).toHaveAttribute('aria-expanded', 'true');
  await expect(realModel).toBeVisible();
  await expect(virtualModel).toBeVisible();

  // 2. Collapse the Real section: the real model hides, virtual stays.
  await realArrow.click();
  await expect(realArrow).toHaveAttribute('aria-expanded', 'false');
  await expect(realModel).toBeHidden();
  await expect(page.locator('.permission-section-body.permission-section-hidden')).toHaveCount(1);
  await expect(virtualModel).toBeVisible();

  // 3. Expand Real again.
  await realArrow.click();
  await expect(realArrow).toHaveAttribute('aria-expanded', 'true');
  await expect(realModel).toBeVisible();

  // 4. Group collapse arrow hides the group's model list (CSS fix).
  await realGroupArrow.click();
  await expect(realModel).toBeHidden();
  await expect(page.locator('.permission-list.permission-list-hidden')).toHaveCount(1);
  await realGroupArrow.click();
  await expect(realModel).toBeVisible();

  // 5. Collapse the Virtual section.
  await virtualArrow.click();
  await expect(virtualArrow).toHaveAttribute('aria-expanded', 'false');
  await expect(virtualModel).toBeHidden();
});

test('real model search matches the displayed canonical model ID', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);
  const providerName = 'canonical-model-search';
  await seedProvider(providerName);

  await page.getByRole('link', { name: 'Providers' }).click();
  await expect(page.locator('#provider-drawer')).toBeHidden();
  await page.getByRole('button', { name: `Browse ${providerName} models` }).click();
  await expect(page.locator('#provider-drawer')).toBeVisible();
  await expect(page.locator('#drawer-edit')).toBeVisible();
  await expect(page.locator('#drawer-delete')).toBeVisible();
  await expect(page.locator('#providers-cards [data-provider-edit]')).toHaveCount(0);
  const search = page.locator('#model-search');
  const row = page.locator('#models-body tr', { hasText: `${providerName}/mock-model` });
  await expect(row).toBeVisible();

  await search.fill(`${providerName}/mock-model`);
  await expect(page.locator('#models-body tr')).toHaveCount(1);
  await expect(row).toBeVisible();
});


test('provider deletion shows the exact name with a working copy button', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);
  const providerName = 'copy-confirm-provider';
  await seedProvider(providerName);

  await page.getByRole('link', { name: 'Providers' }).click();
  await page.getByRole('button', { name: `Browse ${providerName} models` }).click();
  await page.locator('#drawer-delete').click();

  const dialog = page.locator('#confirm-dialog');
  await expect(dialog).toBeVisible();
  await expect(page.locator('#confirm-type-label')).toHaveText('Type the provider name to confirm');
  await expect(page.locator('#confirm-type-value')).toHaveText(providerName);
  await expect(page.locator('#confirm-type-copy')).toBeVisible();

  // Escape closes without deleting, and reopening resets the typed value.
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await expect(page.getByRole('button', { name: `Browse ${providerName} models` })).toBeVisible();
  await page.locator('#drawer-delete').click();
  await expect(page.locator('#confirm-type-value')).toHaveText(providerName);

  // The copy button must land the exact name on the clipboard, not just report success.
  await page.locator('#confirm-type-copy').click();
  await expect(page.locator('#confirm-type-copy-state')).toHaveText('Copied to clipboard.');
  await expect.poll(
    () => page.evaluate(() => navigator.clipboard.readText()),
    { timeout: 3000 }
  ).toBe(providerName);

  // Showing/copying the name does not weaken the typed confirmation.
  await page.locator('#confirm-type').fill('wrong-name');
  await page.locator('#confirm-action').click();
  await expect(page.locator('#confirm-error')).toHaveText('Type the provider name exactly to confirm.');
  await expect(dialog).toBeVisible();

  // Enter in the input confirms; it used to activate Cancel and silently close.
  await page.locator('#confirm-type').fill(providerName);
  await page.locator('#confirm-type').press('Enter');
  await expect(dialog).toBeHidden();
  await expect(page.getByRole('button', { name: `Browse ${providerName} models` })).toHaveCount(0);
});


test('activity loads clear a previously shown error on success', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);

  const providerName = 'browser-errclear';
  const clientName = 'browser-errclear-client';
  await seedProvider(providerName);
  await seedClient(clientName);

  // 1. Per-client dialog: plant a sentinel error, then a successful re-load
  //    (debounced search) must clear it so no stale error lingers.
  await page.getByRole('link', { name: 'Clients' }).click();
  const clientRow = page.locator('#clients-body tr', { hasText: clientName });
  await expect(clientRow).toBeVisible();
  await clientRow.getByRole('button', { name: 'Activity' }).click();
  await expect(page.locator('#activity-dialog')).toBeVisible();

  await page.evaluate(() => { document.querySelector('#activity-error').textContent = 'sentinel-error'; });
  await expect(page.locator('#activity-error')).toHaveText('sentinel-error');

  await page.locator('#activity-search').fill(clientName);
  await expect(page.locator('#activity-error')).toHaveText('');
  await expect(page.locator('#activity-dialog')).toBeVisible();
  await page.getByRole('button', { name: 'Done' }).click();
  await expect(page.locator('#activity-dialog')).toBeHidden();

  // 2. Global activity section: same sentinel-then-success pattern must clear the error.
  await page.locator('#nav-links').getByRole('link', { name: 'Activity' }).click();
  await page.locator('[data-activity-tab="history"]').click();
  await expect(page.locator('#activity-panel-history')).toBeVisible();

  await page.evaluate(() => { document.querySelector('#global-activity-error').textContent = 'sentinel-error'; });
  await page.locator('#global-activity-search').fill(clientName);
  await expect(page.locator('#global-activity-error')).toHaveText('');
  await page.locator('#global-activity-search').fill('');
});

test('client key group: listing badge, create/edit dialog, and filter', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);

  const defaultClient = 'browser-group-default';
  const groupedClient = 'browser-group-lab';
  const groupName = 'testing';

  // Create one key with an explicit group and one with the default.
  const create = async (name, group) => {
    const res = await page.request.post('/api/admin/client-keys', {
      headers: { 'X-CSRF-Token': csrf },
      data: group ? { name, group } : { name }
    });
    expect(res.status()).toBe(201);
  };
  await create(defaultClient, null);
  await create(groupedClient, groupName);

  await page.locator('#nav-links').getByRole('link', { name: 'Clients' }).click();
  await expect(page.locator('#view-clients')).toBeVisible();

  // Listing groups keys under collapsible group headings (like Real Models).
  const groupedHeader = page.locator('#clients-body tr.group-toggle .group-label', { hasText: groupName });
  await expect(groupedHeader).toHaveText(groupName);
  const defaultHeader = page.locator('#clients-body tr.group-toggle .group-label', { hasText: 'default' });
  await expect(defaultHeader).toHaveText('default');

  // A group heading toggles its rows open/closed.
  const groupedRow = page.locator('#clients-body tr.group-row', { hasText: groupedClient });
  await expect(groupedRow).toBeVisible();
  await groupedHeader.click();
  await expect(groupedRow).toBeHidden();
  await groupedHeader.click();
  await expect(groupedRow).toBeVisible();

  // Filter by group narrows the visible group headings.
  await page.locator('#client-group-filter').selectOption(groupName);
  await expect(groupedHeader).toBeVisible();
  await expect(defaultHeader).toBeHidden();
  await page.locator('#client-group-filter').selectOption('');
  await expect(defaultHeader).toBeVisible();

  // Edit dialog prefills the group.
  await groupedRow.getByRole('button', { name: 'Settings' }).click();
  await expect(page.locator('#form-dialog')).toBeVisible();
  await expect(page.locator('#form-dialog input[name="group"]')).toHaveValue(groupName);
  await page.locator('#form-dialog').getByRole('button', { name: 'Cancel' }).click();
  await expect(page.locator('#form-dialog')).toBeHidden();

  // Create dialog defaults group to "default".
  await page.locator('#add-client').click();
  await expect(page.locator('#form-dialog')).toBeVisible();
  await expect(page.locator('#form-dialog input[name="group"]')).toHaveValue('default');
});

test('activity request ID: click-to-copy on secure origin lands the full ID on the clipboard', async ({ page }) => {
  // Mirrors the secure-context assumption the UI itself makes: 127.0.0.1 is a
  // secure-context loopback origin, so the request-ID cell should render with
  // a click affordance and writing the clipboard should succeed.
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);

  const providerName = 'browser-copy-reqid';
  const clientName = 'browser-copy-reqid-client';
  const provider = await seedProvider(providerName);
  const modelsRes = await page.request.get('/api/admin/models');
  const realModel = (await modelsRes.json()).data.find(m => m.provider_id === provider.id && m.upstream_model_id === 'mock-model');
  expect(realModel).toBeTruthy();
  const modelId = `${providerName}/mock-model`;
  const client = await seedClient(clientName);

  // Grant the client access to the provider's model and fire one request so
  // the activity table has at least one row with a server-assigned
  // client_request_id.
  const grantRes = await page.request.put(`/api/admin/client-keys/${client.id}/permissions`, {
    headers: { 'X-CSRF-Token': csrf },
    data: { defaults: [], permissions: [{ kind: 'real', model_id: realModel.id, enabled: true }] }
  });
  expect(grantRes.status()).toBe(204);
  const completion = await page.request.post('/v1/chat/completions', {
    headers: { Authorization: `Bearer ${client.secret}` },
    data: { model: modelId, messages: [{ role: 'user', content: 'copy-reqid' }] }
  });
  expect(completion.status()).toBe(200);

  // Open the per-client Activity dialog.
  await page.getByRole('link', { name: 'Clients' }).click();
  const clientRow = page.locator('#clients-body tr', { hasText: clientName });
  await expect(clientRow).toBeVisible();
  await clientRow.getByRole('button', { name: 'Activity' }).click();
  await expect(page.locator('#activity-dialog')).toBeVisible();

  // On a secure context the cell must carry the click affordance and the
  // full request ID in its dataset (the visible text is only the short
  // 8-char prefix).
  const requestCell = page.locator('#activity-body tr .activity-request-id').first();
  await expect(requestCell).toBeVisible();
  const fullId = await requestCell.getAttribute('data-copy-request-id');
  expect(fullId).toBeTruthy();
  expect(fullId.length).toBeGreaterThan(8);
  expect(await requestCell.getAttribute('role')).toBe('button');
  expect(await requestCell.getAttribute('tabindex')).toBe('0');

  // Clear any prior clipboard contents so the read assertion is unambiguous.
  await page.evaluate(() => navigator.clipboard.writeText(''));
  await requestCell.click();
  await expect(requestCell).toHaveText('Copied');
  await expect(requestCell).toHaveClass(/copied/);
  await expect.poll(
    () => page.evaluate(() => navigator.clipboard.readText()),
    { timeout: 3000 }
  ).toBe(fullId);
  // The cell reverts to the short prefix once the "Copied" indicator clears.
  await expect(requestCell).not.toHaveText('Copied', { timeout: 3000 });

  // Keyboard activation must also copy.
  await page.evaluate(() => navigator.clipboard.writeText(''));
  await requestCell.focus();
  await page.keyboard.press('Enter');
  await expect.poll(
    () => page.evaluate(() => navigator.clipboard.readText()),
    { timeout: 3000 }
  ).toBe(fullId);

  // The same affordance must exist in the Global activity table.
  await page.getByRole('button', { name: 'Done' }).click();
  await expect(page.locator('#activity-dialog')).toBeHidden();
  await page.locator('#nav-links').getByRole('link', { name: 'Activity' }).click();
  await page.locator('[data-activity-tab="history"]').click();
  await expect(page.locator('#activity-panel-history')).toBeVisible();
  const globalCell = page.locator('#global-activity-body tr .activity-request-id').first();
  await expect(globalCell).toBeVisible();
  const globalId = await globalCell.getAttribute('data-copy-request-id');
  expect(globalId).toBeTruthy();
  expect(globalId.length).toBeGreaterThan(8);
});

test('activity request ID: insecure origin renders a plain tooltip, no click affordance', async ({ page }) => {
  // On a plain HTTP origin navigator.clipboard.writeText is unavailable, so
  // the UI must not pretend the cell is clickable. The hover tooltip still
  // shows the full ID.
  await page.addInitScript(() => {
    Object.defineProperty(window, 'isSecureContext', { value: false, configurable: true });
    try { Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true }); } catch {}
  });
  await page.setViewportSize({ width: 1280, height: 800 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);
  const providerName = 'browser-copy-reqid-insecure';
  const clientName = 'browser-copy-reqid-insecure-client';
  const provider = await seedProvider(providerName);
  const modelsRes = await page.request.get('/api/admin/models');
  const realModel = (await modelsRes.json()).data.find(m => m.provider_id === provider.id && m.upstream_model_id === 'mock-model');
  expect(realModel).toBeTruthy();
  const modelId = `${providerName}/mock-model`;
  const client = await seedClient(clientName);
  const grantRes = await page.request.put(`/api/admin/client-keys/${client.id}/permissions`, {
    headers: { 'X-CSRF-Token': csrf },
    data: { defaults: [], permissions: [{ kind: 'real', model_id: realModel.id, enabled: true }] }
  });
  expect(grantRes.status()).toBe(204);
  const completion = await page.request.post('/v1/chat/completions', {
    headers: { Authorization: `Bearer ${client.secret}` },
    data: { model: modelId, messages: [{ role: 'user', content: 'copy-reqid-insecure' }] }
  });
  expect(completion.status()).toBe(200);

  await page.getByRole('link', { name: 'Clients' }).click();
  const clientRow = page.locator('#clients-body tr', { hasText: clientName });
  await expect(clientRow).toBeVisible();
  await clientRow.getByRole('button', { name: 'Activity' }).click();
  await expect(page.locator('#activity-dialog')).toBeVisible();

  const requestCell = page.locator('#activity-body tr .activity-request-id').first();
  await expect(requestCell).toBeVisible();
  // No click affordance: no data-copy-request-id, no role/tabindex.
  expect(await requestCell.getAttribute('data-copy-request-id')).toBeNull();
  expect(await requestCell.getAttribute('role')).toBeNull();
  expect(await requestCell.getAttribute('tabindex')).toBeNull();
  // The full ID is still in the title for hover-to-reveal.
  const title = await requestCell.getAttribute('title');
  expect(title?.length || 0).toBeGreaterThan(8);
});

test('virtual-model target combobox: unique upstream_model_id match auto-accepts without an explicit pick', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);
  const providerName = 'vm-exact-match';
  const provider = await createProvider(page, csrf, providerName);

  // Add a second upstream model so we can prove exact-match resolves to it,
  // not whatever the combobox pre-selects. Name it so it sorts after
  // 'mock-model' (the mock's only default) — the router's models endpoint
  // orders by upstream_model_id, so 'mock-model' becomes option[0] and the
  // typed match can only land on this second one via the auto-accept.
  const extraModelID = 'zoo-extra';
  await mockAddModel(page, extraModelID);
  await refreshProviderApi(page, csrf, provider.id);

  const modelsRes = await page.request.get('/api/admin/models?all=1');
  const allModels = (await modelsRes.json()).data;
  const extra = allModels.find(m => m.provider_name === providerName && m.upstream_model_id === extraModelID);
  expect(extra).toBeTruthy();
  const mock = allModels.find(m => m.provider_name === providerName && m.upstream_model_id === 'mock-model');
  expect(mock).toBeTruthy();

  // Seed a virtual group so the create dialog has a group to pick.
  const groupRes = await page.request.post('/api/admin/virtual-groups', { headers: { 'X-CSRF-Token': csrf }, data: { name: 'vm-exact-match-vg' } });
  expect(groupRes.status()).toBe(201);

  await page.getByRole('link', { name: 'Virtual Models' }).click();
  await page.getByRole('button', { name: '+ Virtual model' }).click();
  await expect(page.getByRole('heading', { name: 'Create virtual model' })).toBeVisible();

  const fixedInput = page.locator('[data-fixed-target] input[type="text"]');
  const fixedHidden = page.locator('[data-fixed-target] input[type="hidden"]');
  await expect(fixedInput).toBeVisible();

  // The dialog pre-selects the first option in the list. Capture it so we
  // can later prove the exact-match resolution landed on a different one.
  const preSelectedId = await fixedHidden.inputValue();
  expect(preSelectedId).toBeTruthy();
  expect(preSelectedId).not.toBe(extra.id);

  // Clear the visible field, then type the exact upstream_model_id of the
  // second model. The hidden provider_model_id should auto-resolve to it
  // without an explicit dropdown pick — there is only one match.
  await fixedInput.click();
  await fixedInput.press('Control+A');
  await fixedInput.press('Delete');
  await expect(fixedHidden).toHaveValue('');
  // The dialog builds its options from the models loaded when it opened. Wait
  // until the new model is actually offered before typing, so a slow or stale
  // load fails here with a clear cause instead of as an unmatched exact value.
  await expect(page.locator('.combobox-list li', { hasText: `${providerName} / ${extraModelID}` })).toHaveCount(1);
  await expect(fixedInput).toBeFocused();
  await fixedInput.pressSequentially(extraModelID);
  await expect(fixedHidden).toHaveValue(extra.id);
  await expect(fixedHidden).not.toHaveValue(preSelectedId);

  // Submitting the create form should succeed; the new virtual model routes
  // to the second model, not the pre-selected first option.
  await page.locator('#entity-form').getByLabel('Virtual model name').fill('exact-match-route');
  await page.locator('#entity-form').getByLabel('Virtual group').selectOption({ label: 'vm-exact-match-vg' });
  // Sanity: the hidden target_model field must still be populated right up
  // until we click Create; the exact-match reconciliation set it on input.
  await expect(fixedHidden).toHaveValue(extra.id);
  await page.getByRole('button', { name: 'Create route' }).click();
  // If the dialog stays open, surface the server error so the failure is
  // self-explanatory in the log.
  await page.locator('#form-dialog').waitFor({ state: 'hidden', timeout: 8000 }).catch(async () => {
    const err = (await page.locator('#dialog-error').textContent()) || '<no error>';
    const hidden = await fixedHidden.inputValue();
    throw new Error(`Create dialog did not close; server error: ${err}; hidden=${hidden}`);
  });

  const listRes = await page.request.get('/api/admin/virtual-models?search=exact-match-route');
  expect(listRes.ok()).toBeTruthy();
  const found = (await listRes.json()).data.find(m => m.canonical_model_id === 'vm-exact-match-vg/exact-match-route');
  expect(found).toBeTruthy();
  expect(found.targets[0].provider_model_id).toBe(extra.id);

  // Cleanup: remove the virtual model and group, plus the extra upstream model.
  await page.request.delete(`/api/admin/virtual-models/${found.id}`, { headers: { 'X-CSRF-Token': csrf } });
  const groupList = await (await page.request.get('/api/admin/virtual-groups?search=vm-exact-match-vg')).json();
  const group = groupList.data.find(g => g.name === 'vm-exact-match-vg');
  if (group) await page.request.delete(`/api/admin/virtual-groups/${group.id}`, { headers: { 'X-CSRF-Token': csrf } });
  await mockRemoveModel(page, extraModelID);
  await refreshProviderApi(page, csrf, provider.id);
});

test('virtual-model target combobox: ambiguous upstream_model_id match does not auto-accept', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);

  // Create two providers that both expose the same upstream_model_id. This
  // is the common case (e.g. openai/gpt-x and openrouter/gpt-x). Typing
  // the shared ID must NOT silently pick one — the operator must choose.
  const sharedModelID = 'gpt-shared';
  const providerA = await createProvider(page, csrf, 'vm-ambiguous-a');
  const providerB = await createProvider(page, csrf, 'vm-ambiguous-b');
  await mockAddModel(page, sharedModelID);
  await refreshProviderApi(page, csrf, providerA.id);
  await refreshProviderApi(page, csrf, providerB.id);

  const modelsRes = await page.request.get('/api/admin/models?all=1');
  const allModels = (await modelsRes.json()).data;
  const matches = allModels.filter(m => m.upstream_model_id === sharedModelID);
  expect(matches.length).toBe(2);

  // Seed a virtual group so the create dialog has a group to pick.
  const groupRes = await page.request.post('/api/admin/virtual-groups', { headers: { 'X-CSRF-Token': csrf }, data: { name: 'vm-ambiguous-vg' } });
  expect(groupRes.status()).toBe(201);

  await page.getByRole('link', { name: 'Virtual Models' }).click();
  await page.getByRole('button', { name: '+ Virtual model' }).click();
  await expect(page.getByRole('heading', { name: 'Create virtual model' })).toBeVisible();

  const fixedInput = page.locator('[data-fixed-target] input[type="text"]');
  const fixedHidden = page.locator('[data-fixed-target] input[type="hidden"]');
  await expect(fixedInput).toBeVisible();

  // Clear the field and type the shared upstream_model_id. The hidden value
  // must stay empty because there are two matches — auto-accept only fires
  // for a unique match.
  await fixedInput.click();
  await fixedInput.press('Control+A');
  await fixedInput.press('Delete');
  await expect(fixedHidden).toHaveValue('');
  // Both providers' copies of the model must be on offer before typing, and
  // the field must still hold focus; type as a user would, key by key.
  await expect(page.locator('.combobox-list li', { hasText: `/ ${sharedModelID}` })).toHaveCount(2);
  await expect(fixedInput).toBeFocused();
  await fixedInput.pressSequentially(sharedModelID);
  await expect(fixedHidden).toHaveValue('');

  // The dropdown should show both provider choices so the operator can pick.
  const listItems = page.locator('[data-fixed-target] .combobox-list li');
  await expect(listItems).toHaveCount(2);
  await expect(listItems.nth(0)).toContainText('vm-ambiguous-a');
  await expect(listItems.nth(1)).toContainText('vm-ambiguous-b');

  // Cleanup: remove the group and extra model.
  await page.request.delete(`/api/admin/providers/${providerA.id}`, { headers: { 'X-CSRF-Token': csrf } });
  await page.request.delete(`/api/admin/providers/${providerB.id}`, { headers: { 'X-CSRF-Token': csrf } });
  const groupList = await (await page.request.get('/api/admin/virtual-groups?search=vm-ambiguous-vg')).json();
  const group = groupList.data.find(g => g.name === 'vm-ambiguous-vg');
  if (group) await page.request.delete(`/api/admin/virtual-groups/${group.id}`, { headers: { 'X-CSRF-Token': csrf } });
  await mockRemoveModel(page, sharedModelID);
});

test('virtual-model target combobox: non-matching text still blocks submission', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);
  const providerName = 'vm-nomatch';
  const provider = await createProvider(page, csrf, providerName);

  // Seed a virtual group so the create dialog has a group to pick.
  const groupRes = await page.request.post('/api/admin/virtual-groups', { headers: { 'X-CSRF-Token': csrf }, data: { name: 'vm-nomatch-vg' } });
  expect(groupRes.status()).toBe(201);

  await page.getByRole('link', { name: 'Virtual Models' }).click();
  await page.getByRole('button', { name: '+ Virtual model' }).click();
  await expect(page.getByRole('heading', { name: 'Create virtual model' })).toBeVisible();

  const fixedInput = page.locator('[data-fixed-target] input[type="text"]');
  const fixedHidden = page.locator('[data-fixed-target] input[type="hidden"]');
  await expect(fixedInput).toBeVisible();

  // Clear the field, then type a string that doesn't match any upstream
  // model. Hidden value must stay empty and submit must error.
  await fixedInput.click();
  await fixedInput.press('Control+A');
  await fixedInput.press('Delete');
  await expect(fixedHidden).toHaveValue('');
  await fixedInput.fill('not-a-real-model-xyz');
  await expect(fixedHidden).toHaveValue('');

  await page.locator('#entity-form').getByLabel('Virtual model name').fill('no-match-route');
  await page.getByRole('button', { name: 'Create route' }).click();
  await expect(page.locator('#dialog-error')).toContainText('Choose a target model.');
  await expect(page.locator('#form-dialog')).toBeVisible();

  // Cancel and clean up the group so we leave the suite tidy.
  // Scope to the dialog: virtual-group rows are role=button after the UI
  // restructure, so a page-wide name match can also hit a group named
  // "cancel-route-vg" left behind by the inline-picker test.
  await page.locator('#form-dialog').getByRole('button', { name: 'Cancel', exact: true }).click();
  const groupList = await (await page.request.get('/api/admin/virtual-groups?search=vm-nomatch-vg')).json();
  const group = groupList.data.find(g => g.name === 'vm-nomatch-vg');
  if (group) await page.request.delete(`/api/admin/virtual-groups/${group.id}`, { headers: { 'X-CSRF-Token': csrf } });
});

test('mobile: ordered-fallback add-model dropdown stays within the viewport', async ({ page }) => {
await page.setViewportSize({ width: 390, height: 844 });
await openAdmin(page);
const csrf = await adminCsrf(page);
const providerName = 'vm-mobile-list';
const provider = await createProvider(page, csrf, providerName);
// The mock's only default model is mock-model (the sole target here), so add
// another available model for the add-model picker to offer.
await mockAddModel(page, 'mobile-fb-extra');
await refreshProviderApi(page, csrf, provider.id);
const modelsRes = await page.request.get('/api/admin/models?all=1');
const real = (await modelsRes.json()).data.find(m => m.provider_name === providerName && m.upstream_model_id === 'mock-model');
expect(real).toBeTruthy();

  const groupRes = await page.request.post('/api/admin/virtual-groups', { headers: { 'X-CSRF-Token': csrf }, data: { name: 'vm-mobile-list-vg' } });
  expect(groupRes.status()).toBe(201);
  const group = await groupRes.json();
  const virtualRes = await page.request.post('/api/admin/virtual-models', { headers: { 'X-CSRF-Token': csrf }, data: { group_id: group.id, name: 'mobile-fb', routing_mode: 'ordered_fallback', targets: [{ provider_model_id: real.id, enabled: true }] } });
  expect(virtualRes.status()).toBe(201);
  const virtual = await virtualRes.json();

await page.goto('/#virtual');
await expect(page.locator('#view-virtual')).toBeVisible();
// Mobile edits the fallback chain inline on the card; the desktop dialog
// hides [data-fallback-targets] at this width.
const card = page.locator('.virtual-model-card', { hasText: 'vm-mobile-list-vg/mobile-fb' });
await expect(card).toBeVisible();
await card.locator('.mobile-card-head').click();

const box = card.locator('[data-mobile-target-add]');
const input = box.locator('input[type="text"]');
await input.click();
const list = box.locator('.combobox-list');
await expect(list).toBeVisible();

// The fixed dropdown must stay fully inside the viewport on a phone. Asserting
// the outcome (it is on screen) rather than hand-computed box arithmetic keeps
// this meaningful if the viewport or dropdown width ever changes.
await expect(list).toBeInViewport({ ratio: 1 });

await input.click();
await expect(list).toBeHidden();
await page.request.delete(`/api/admin/virtual-models/${virtual.id}`, { headers: { 'X-CSRF-Token': csrf } });
await page.request.delete(`/api/admin/virtual-groups/${group.id}`, { headers: { 'X-CSRF-Token': csrf } });
});

test('mobile: virtual model card exposes usage strip and a scoped Activity button', async ({ page }) => {
await page.setViewportSize({ width: 390, height: 844 });
await openAdmin(page);
const csrf = await adminCsrf(page);
const providerName = 'vm-mobile-activity';
const provider = await createProvider(page, csrf, providerName);
const modelsRes = await page.request.get('/api/admin/models?all=1');
const real = (await modelsRes.json()).data.find(m => m.provider_name === providerName && m.upstream_model_id === 'mock-model');
expect(real).toBeTruthy();

const groupRes = await page.request.post('/api/admin/virtual-groups', { headers: { 'X-CSRF-Token': csrf }, data: { name: 'vm-mobile-activity-vg' } });
expect(groupRes.status()).toBe(201);
const group = await groupRes.json();
const virtualRes = await page.request.post('/api/admin/virtual-models', { headers: { 'X-CSRF-Token': csrf }, data: { group_id: group.id, name: 'mobile-activity', routing_mode: 'fixed', targets: [{ provider_model_id: real.id, enabled: true }] } });
expect(virtualRes.status()).toBe(201);
const virtual = await virtualRes.json();

await page.goto('/#virtual');
await expect(page.locator('#view-virtual')).toBeVisible();
const card = page.locator('.virtual-model-card', { hasText: 'vm-mobile-activity-vg/mobile-activity' });
await expect(card).toBeVisible();

// The usage strip mirrors the real-model mobile card: one 1h/24h/7d cell per
// window, visible without expanding the card.
await expect(card.locator('.mobile-card-usage > span')).toHaveCount(3);
await expect(card.locator('.mobile-card-usage')).toBeVisible();

await card.locator('.mobile-card-head').click();
const activity = card.getByRole('button', { name: 'Activity', exact: true });
await expect(activity).toBeVisible();
await expect(activity).toBeInViewport();
await activity.click();
await expect(page.locator('#activity-dialog')).toBeVisible();
await expect(page.locator('#activity-title')).toContainText('mobile-activity');
await page.locator('#done-activity').click();

await page.request.delete(`/api/admin/virtual-models/${virtual.id}`, { headers: { 'X-CSRF-Token': csrf } });
await page.request.delete(`/api/admin/virtual-groups/${group.id}`, { headers: { 'X-CSRF-Token': csrf } });
});

test('provider picker searches the full catalogue, configures defaults, and serves local logos', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const externalAssetRequests = [];
  page.on('request', request => { if (new URL(request.url()).origin !== new URL(page.url()).origin) externalAssetRequests.push(request.url()); });
  const catalogue = (await (await page.request.get('/api/admin/provider-types')).json()).data;
  await page.getByRole('link', { name: 'Providers' }).click();
  await page.locator('#add-provider').click();
  const dialog = page.locator('#form-dialog');
  const search = dialog.getByRole('searchbox', { name: 'Search provider types' });
  const allOptions = dialog.locator('[data-provider-type-option]');
  const options = dialog.locator('[data-provider-type-option]:not([hidden])');
  const option = type => dialog.locator(`[data-provider-type-option="${type}"]`);
  const pickType = async type => { await search.fill(catalogue.find(item => item.type === type).label); await option(type).click(); };
  const back = () => dialog.getByRole('button', { name: /choose another provider/i }).click();

  // Full catalogue, commonly used types first, setup fields gated behind a pick.
  await expect(allOptions).toHaveCount(catalogue.length);
  await expect(options.first()).toHaveAttribute('data-provider-type-option', 'openai');
  await expect(option('llama-cpp')).toHaveCount(1);
  await expect(dialog.locator('[data-provider-setup]')).toBeHidden();
  await expect(dialog.locator('#dialog-submit')).toBeHidden();
  await search.fill('zzz-nomatch');
  await expect(options).toHaveCount(0);
  const keylessTypes = catalogue.filter(item => !item.credential_needed && item.auth_mode !== 'oauth').map(item => item.type);
  await search.fill('no credential');
  await expect(options).toHaveCount(keylessTypes.length);
  await expect(option('opencode-free')).toBeVisible();

  // Enter in the search box chooses the top visible match rather than letting
  // the form submit against the still-empty hidden type input.
  await search.fill('opencode-free');
  await search.press('Enter');
  await expect(dialog.locator('[data-provider-setup]')).toBeVisible();
  await expect(dialog.locator('[name="type"]')).toHaveValue('opencode-free');
  await expect(dialog.locator('[data-credential-create]')).toBeHidden();
  await expect(dialog.locator('[name="credential"]')).toHaveJSProperty('required', false);
  await expect(dialog.locator('#dialog-submit')).toBeVisible();

  // Back keeps no selection submitted and re-opens the picker.
  await back();
  await expect(dialog.locator('[data-provider-setup]')).toBeHidden();
  await expect(dialog.locator('#dialog-submit')).toBeHidden();

  // API-key type: default base URL filled, credential required.
  await pickType('openai');
  await expect(dialog.locator('[name="base_url"]')).toHaveValue('https://api.openai.com/v1');
  await expect(dialog.locator('[name="credential"]')).toHaveJSProperty('required', true);
  await expect(dialog.locator('#dialog-submit')).toHaveText('Add & discover');

  // OAuth type: submit label switches to the connect flow; no credential field.
  await back();
  await pickType('github-copilot');
  await expect(dialog.locator('#dialog-submit')).toHaveText('Connect with GitHub Copilot');
  await expect(dialog.locator('[data-credential-create]')).toBeHidden();

  // An OAuth subscription's upstream is not the operator's choice, so the
  // wizard never shows a base URL field for one. The input stays in the DOM
  // (it carries the type's default upstream into the create request) but must
  // not be visible or editable.
  await expect(dialog.getByLabel('Base URL')).toBeHidden();
  await expect(dialog.locator('[name="base_url"]')).not.toBeVisible();

  await back();
  await pickType('claude-subscription');
  await expect(dialog.getByLabel('Base URL')).toBeHidden();
  await expect(dialog.locator('#dialog-submit')).toHaveText('Connect with Claude Code Subscription');

  // Picking a non-OAuth type afterwards brings the field back for real use.
  // Custom-endpoint type: base URL required and native-protocol controls exposed.
  await back();
  await pickType('generic-openai');
  await expect(dialog.getByLabel('Base URL')).toBeVisible();
  await expect(dialog.locator('[name="base_url"]')).toHaveJSProperty('required', true);
  await expect(dialog.locator('[data-protocol-config]')).toBeVisible();
  await expect(dialog.locator('[data-protocol-config]')).not.toHaveAttribute('hidden');

  // A reviewed logo renders from a same-origin asset and never falls back.
  await back();
  await search.fill('Anthropic');
  const anthropic = option('anthropic');
  await expect(anthropic.locator('img')).toHaveAttribute('src', '/media/providers/anthropic.svg');
  await expect(anthropic.locator('img')).toHaveJSProperty('complete', true);
  await expect(anthropic.locator('.provider-mark-fallback')).toHaveCount(0);
  const asset = await page.request.get('/media/providers/anthropic.svg');
  expect(asset.ok()).toBeTruthy();
  expect(asset.headers()['content-type']).toContain('image/svg+xml');

  // Every catalogued type now maps to a local mark; llama.cpp serves its
  // vendored upstream asset rather than a monogram.
  await search.fill('llama');
  const llamaCpp = option('llama-cpp');
  await expect(llamaCpp.locator('img')).toHaveAttribute('src', '/media/providers/llama-cpp.svg');
  await expect(llamaCpp.locator('.provider-mark-fallback')).toHaveCount(0);

  // The monogram fallback still covers an asset that fails to load: the
  // document-level error handler swaps the broken image for its initials.
  await page.evaluate(() => {
    const mark = document.createElement('span');
    mark.id = 'logo-fallback-probe';
    mark.className = 'provider-mark';
    mark.innerHTML = '<img src="/media/providers/__missing__.svg" alt=""><span class="provider-mark-initials">MM</span>';
    document.body.appendChild(mark);
  });
  const probe = page.locator('#logo-fallback-probe');
  await expect(probe).toHaveClass(/provider-mark-fallback/);
  await expect(probe.locator('img')).toHaveCount(0);
  await expect(probe.locator('.provider-mark-initials')).toBeVisible();

  // Mobile: the option list stays inside the viewport and remains scrollable.
  await page.setViewportSize({ width: 390, height: 844 });
  const listBox = await dialog.locator('.provider-type-options').boundingBox();
  expect(listBox.x).toBeGreaterThanOrEqual(0);
  expect(listBox.x + listBox.width).toBeLessThanOrEqual(390);
  await expect(dialog.locator('.provider-type-options')).toHaveCSS('overflow-y', 'auto');
  await dialog.getByRole('button', { name: 'Cancel' }).click();

  // A real provider of a logo-mapped type shows the same mark on its card.
  // opencode-free is keyless, so no credential is needed for creation; its
  // discovery may fail against the mock upstream, which the card tolerates.
  const csrf = await adminCsrf(page);
  const created = await page.request.post('/api/admin/providers', { headers: { 'X-CSRF-Token': csrf }, data: { name: 'logo-card', type: 'opencode-free', base_url: MOCK_BASE } });
  expect(created.status()).toBe(201);
  const named = await created.json();
  await page.reload();
  await page.getByRole('link', { name: 'Providers' }).click();
  const cardMark = page.locator(`[data-provider-id="${named.id}"] .provider-card-mark`);
  await expect(cardMark.locator('img')).toHaveAttribute('src', '/media/providers/opencode.svg');
  await expect(cardMark.locator('.provider-mark-fallback')).toHaveCount(0);
  await page.request.delete(`/api/admin/providers/${named.id}`, { headers: { 'X-CSRF-Token': csrf } });
  await expect.poll(() => externalAssetRequests).toHaveLength(0);
});

test('search fields suppress browser autofill and the / hotkey still focuses them', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);

  // Chrome/Edge only offer their remembered-terms dropdown for type="search",
  // which autocomplete="off" does not suppress. Every search box is a plain
  // text input with role="searchbox" plus the password-manager opt-outs.
  const searchIds = [
    '#client-search', '#provider-search', '#model-search', '#virtual-search',
    '#global-activity-search', '#platform-account-search'
  ];
  for (const id of searchIds) {
    const input = page.locator(id);
    await expect(input, id).toHaveAttribute('type', 'text');
    await expect(input, id).toHaveAttribute('role', 'searchbox');
    await expect(input, id).toHaveAttribute('autocomplete', 'off');
    await expect(input, id).toHaveAttribute('data-1p-ignore', '');
  }
  await expect(page.locator('input[type="search"]')).toHaveCount(0);

  // The / hotkey used to select on type="search"; it must still reach the
  // current view's search box now that no input carries that type. An empty
  // Virtual Models page hides its search box, so seed a route instead of
  // depending on what earlier tests left on this worker's router.
  const csrf = await adminCsrf(page);
  const provider = await seedProvider('hotkey-provider');
  const models = (await (await page.request.get(`/api/admin/providers/${provider.id}/models`)).json()).data;
  const group = await (await page.request.post('/api/admin/virtual-groups', { headers: { 'X-CSRF-Token': csrf }, data: { name: 'hotkey-vg' } })).json();
  const route = await page.request.post('/api/admin/virtual-models', { headers: { 'X-CSRF-Token': csrf }, data: { group_id: group.id, name: 'coding', target_provider_id: provider.id, target_model_id: models.find(model => model.upstream_model_id === 'mock-model').id } });
  expect(route.status()).toBe(201);
  await page.locator('[data-view="virtual"]').first().click();
  await expect(page.locator('#view-virtual')).toBeVisible();
  await page.locator('body').click({ position: { x: 5, y: 5 } });
  await page.keyboard.press('/');
  await expect(page.locator('#virtual-search')).toBeFocused();
});
