const { test, expect } = require('@playwright/test');
const { openAdmin, adminCsrf, createProvider } = require('./helpers');

test('virtual target pickers block loops on desktop and mobile', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openAdmin(page);
  const csrf = await adminCsrf(page);
  const headers = { 'X-CSRF-Token': csrf };
  const provider = await createProvider(page, csrf, 'nested-picker');
  const models = await page.request.get('/api/admin/models?all=1');
  const real = (await models.json()).data.find(model => model.provider_id === provider.id && model.upstream_model_id === 'mock-model');
  const group = await page.request.post('/api/admin/virtual-groups', { headers, data: { name: 'nested-picker-vg' } });
  expect(group.status()).toBe(201);
  const groupID = (await group.json()).id;
  const create = async (name, target, routingMode = 'fixed') => {
    const result = await page.request.post('/api/admin/virtual-models', { headers, data: {
      group_id: groupID, name, routing_mode: routingMode, targets: [{ ...target, enabled: true }]
    } });
    expect(result.status()).toBe(201);
    return (await result.json()).id;
  };
  const child = await create('child', { provider_model_id: real.id }, 'ordered_fallback');
  const parent = await create('parent', { target_virtual_model_id: child });
  const spare = await create('spare', { provider_model_id: real.id });

  await page.goto('/#virtual');
  await page.locator(`[data-virtual-edit="${child}"]`).click();
  const dialog = page.locator('#form-dialog');
  const desktopInput = dialog.locator('[data-fallback-targets] input[role="combobox"]');
  await expect(desktopInput).toHaveValue('nested-picker / mock-model');
  await desktopInput.fill('nested-picker-vg/parent');
  const loop = dialog.getByRole('option', { name: /Virtual · nested-picker-vg\/parent/ });
  await expect(loop).toBeVisible();
  await expect(loop).toHaveAttribute('aria-disabled', 'true');
  await expect(loop).toHaveClass('combobox-cycle');
  await expect(loop).toContainText('nested-picker-vg/child → nested-picker-vg/parent → nested-picker-vg/child');
  await expect(loop).toHaveCSS('color', 'rgb(146, 46, 42)');
  await desktopInput.press('Enter');
  await expect(dialog.locator('[data-fallback-targets] [name="target_model"]')).toHaveValue('');
  await dialog.press('Escape');
  await page.locator(`[data-virtual-edit="${parent}"]`).click();
  await expect(dialog.locator('[data-fixed-target] input[role="combobox"]')).toHaveValue('Virtual · nested-picker-vg/child');
  await dialog.press('Escape');

  await page.setViewportSize({ width: 390, height: 844 });
  const card = page.locator(`[data-mobile-card="${child}"]`);
  await card.locator('.mobile-card-head').click();
  const mobileInput = card.getByRole('combobox', { name: 'Add model to fallback queue' });
  await mobileInput.fill('nested-picker-vg/parent');
  const mobileLoop = card.getByRole('option', { name: /Virtual · nested-picker-vg\/parent/ });
  await expect(mobileLoop).toBeVisible();
  await expect(mobileLoop).toHaveAttribute('aria-disabled', 'true');
  await expect(mobileLoop).toHaveCSS('color', 'rgb(146, 46, 42)');
  await mobileLoop.dispatchEvent('mousedown');
  await expect(card.locator('.mobile-target-row')).toHaveCount(1);

  await mobileInput.fill('nested-picker-vg/spare');
  await card.getByRole('option', { name: 'Virtual · nested-picker-vg/spare' }).click();
  await expect(card.locator('.mobile-target-row')).toHaveCount(2);
  await card.getByRole('button', { name: 'Apply changes' }).click();
  await expect(card.getByRole('button', { name: 'Apply changes' })).toBeDisabled();

  const routes = await page.request.get('/api/admin/virtual-models?search=nested-picker-vg');
  const saved = (await routes.json()).data.find(model => model.id === child);
  expect(saved.targets[1].target_virtual_model_id).toBe(spare);
  for (const id of [parent, child, spare]) {
    expect((await page.request.delete(`/api/admin/virtual-models/${id}`, { headers })).status()).toBe(204);
  }
  expect((await page.request.delete(`/api/admin/virtual-groups/${groupID}`, { headers })).status()).toBe(204);
  expect((await page.request.delete(`/api/admin/providers/${provider.id}`, { headers })).status()).toBe(204);
});
