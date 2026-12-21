import '../utils/__tests__/embedded-url.spec'
import { nextTick, ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import CodexEvalView from '@/views/admin/CodexEvalView.vue'
import { buildEmbeddedUrl } from '@/utils/embedded-url'

const localeRef = ref('en')
vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key, locale: localeRef }),
}))

describe('codex-eval embedded url contract', () => {
  const originalLocation = window.location

  beforeEach(() => {
    localeRef.value = 'en'
    document.documentElement.classList.remove('dark')
    Object.defineProperty(window, 'location', {
      value: {
        origin: 'http://127.0.0.1:8080',
        href: 'http://127.0.0.1:8080/admin/codex-eval',
      },
      writable: true,
      configurable: true,
    })
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    Object.defineProperty(window, 'location', {
      value: originalLocation,
      writable: true,
      configurable: true,
    })
    document.documentElement.classList.remove('dark')
    vi.restoreAllMocks()
  })

  it('resolves opted-in /codex-eval against nonstandard port origin and tracks theme and locale', async () => {
    const wrapper = mount(CodexEvalView, {
      global: { stubs: { AppLayout: { template: '<div><slot /></div>' } } },
    })
    try {
      const iframe = wrapper.get('iframe')
      const initial = new URL(iframe.attributes('src')!)
      expect(initial.origin).toBe('http://127.0.0.1:8080')
      expect(initial.pathname).toBe('/codex-eval')
      expect(initial.searchParams.get('theme')).toBe('light')
      expect(initial.searchParams.get('lang')).toBe('en')
      expect(initial.searchParams.get('ui_mode')).toBe('embedded')
      expect(initial.searchParams.get('src_host')).toBe('http://127.0.0.1:8080')
      expect(initial.searchParams.get('src_url')).toBe('http://127.0.0.1:8080/admin/codex-eval')

      document.documentElement.classList.add('dark')
      localeRef.value = 'zh'
      await nextTick()
      await Promise.resolve()
      await nextTick()

      const updated = new URL(iframe.attributes('src')!)
      expect(updated.origin).toBe('http://127.0.0.1:8080')
      expect(updated.searchParams.get('theme')).toBe('dark')
      expect(updated.searchParams.get('lang')).toBe('zh')
    } finally {
      wrapper.unmount()
    }
  })

  it('requires opt-in for local paths and rejects authority escapes', () => {
    expect(buildEmbeddedUrl('/local')).toBe('/local')
    for (const input of ['', 'not a url', '//evil.example/path', '/\\evil.example/path', '/\n/evil.example/path']) {
      expect(buildEmbeddedUrl(input, 1, 'tok', 'dark', 'zh', true)).toBe(input)
    }
  })

  it('falls back cleanly when window is unavailable', () => {
    vi.stubGlobal('window', undefined)
    expect(buildEmbeddedUrl('/codex-eval', undefined, undefined, 'light', 'en', true)).toBe('/codex-eval')
    const absolute = new URL(buildEmbeddedUrl('https://custom.example/page', undefined, undefined, 'dark', 'zh', true))
    expect(absolute.origin).toBe('https://custom.example')
    expect(absolute.searchParams.has('src_host')).toBe(false)
    expect(absolute.searchParams.has('src_url')).toBe(false)
  })
})
