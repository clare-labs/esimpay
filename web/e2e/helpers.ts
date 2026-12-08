import AxeBuilder from '@axe-core/playwright'
import { expect, type Locator, type Page, type TestInfo } from '@playwright/test'
import jsQR from 'jsqr'

// Relative to web/, where `pnpm e2e` runs.
export const SCREENSHOT_DIR = 'e2e-screenshots'

/** Saves a screenshot as e2e-screenshots/<project>/<name>.png. Full page unless a modal is open. */
export async function shot(page: Page, info: TestInfo, name: string, fullPage = true) {
  const file = `${SCREENSHOT_DIR}/${info.project.name}/${name}.png`
  // Let entrance animations settle so the picture shows the resting state.
  await page.waitForTimeout(500)
  await page.screenshot({ path: file, fullPage })
  return file
}

/** Runs axe on the page (open shadow roots included) and fails on serious or critical violations. */
export async function expectAccessible(page: Page, state: string) {
  const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']).analyze()
  const bad = results.violations.filter((v) => v.impact === 'serious' || v.impact === 'critical')
  const summary = bad.map((v) => `${v.id} (${v.impact}): ${v.nodes.map((n) => n.target.join(' ')).join(', ')}`)
  expect(summary, `axe violations on "${state}"`).toEqual([])
  console.log(`axe "${state}": ${results.violations.length} violations, 0 serious or critical`)
}

export async function expectNoHorizontalScroll(page: Page) {
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  expect(overflow).toBeLessThanOrEqual(0)
}

/** Rasterises the QR <svg> in the page and decodes it with jsQR. */
export async function decodeQr(qr: Locator) {
  const image = await qr.evaluate(async (svg: SVGSVGElement) => {
    const scale = 6
    const size = svg.viewBox.baseVal.width * scale
    const url = URL.createObjectURL(new Blob([svg.outerHTML], { type: 'image/svg+xml' }))
    const img = new Image()
    img.src = url
    await img.decode()
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = size
    const ctx = canvas.getContext('2d')!
    ctx.imageSmoothingEnabled = false
    ctx.drawImage(img, 0, 0, size, size)
    URL.revokeObjectURL(url)
    return { size, data: Array.from(ctx.getImageData(0, 0, size, size).data) }
  })
  return jsQR(Uint8ClampedArray.from(image.data), image.size, image.size)?.data ?? null
}

/** The element that has focus, looking through shadow roots, described as the person would hear it. */
export function focusedName(page: Page) {
  return page.evaluate(() => {
    let el = document.activeElement
    while (el?.shadowRoot?.activeElement) el = el.shadowRoot.activeElement
    if (!el) return ''
    if (el instanceof HTMLInputElement) return `input:${el.placeholder || el.labels?.[0]?.textContent || ''}`
    if (el instanceof HTMLSelectElement) return `select:${el.labels?.[0]?.textContent ?? ''}`
    return (el.getAttribute('aria-label') || el.textContent || '').trim()
  })
}

/** Presses Tab until the focused element's name matches. Keyboard input only. */
export async function tabTo(page: Page, name: RegExp, max = 80) {
  const seen: string[] = []
  for (let i = 0; i < max; i++) {
    await page.keyboard.press('Tab')
    const current = await focusedName(page)
    if (name.test(current)) return
    seen.push(current)
  }
  throw new Error(`Tab never reached ${name}; saw: ${seen.join(' | ')}`)
}
