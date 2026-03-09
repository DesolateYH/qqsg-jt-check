import { test, expect } from '@playwright/test';

test('截图OCR链路基础可用', async ({ page }) => {
  await page.goto('/');
  await expect(page.getByText('截图 OCR 管理系统')).toBeVisible();
  await expect(page.getByRole('button', { name: '截图并识别' })).toBeVisible();
  await expect(page.getByRole('button', { name: '仅截图预览' })).toBeVisible();
});

