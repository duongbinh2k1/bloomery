import { readdirSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { defineConfig, type DefaultTheme } from 'vitepress'

// The site reads docs/ in place (ADR 0034): docs/en is canonical, docs/vi
// mirrors it, ADRs and design notes are English only.
const docs = fileURLToPath(new URL('../../docs', import.meta.url))
// Pages under docs/ sit outside this package, so imports the compiled
// pages make (vue, vue/server-renderer) are pointed at its node_modules.
const vueDir = fileURLToPath(new URL('../node_modules/vue', import.meta.url))
const repo = 'https://github.com/duongbinh2k1/bloomery'

// adrs lists docs/adr/NNNN-*.md with the title from each file's heading.
function adrs(): DefaultTheme.SidebarItem[] {
  return readdirSync(`${docs}/adr`)
    .filter((f) => /^\d{4}-.+\.md$/.test(f) && !f.startsWith('0000-'))
    .sort()
    .map((f) => {
      const heading = readFileSync(`${docs}/adr/${f}`, 'utf8').split('\n', 1)[0]
      return { text: heading.replace(/^#\s*/, '').replace(' — ', ' '), link: `/adr/${f.replace(/\.md$/, '')}` }
    })
}

function sidebar(lang: 'en' | 'vi'): DefaultTheme.Sidebar {
  const t = lang === 'en'
    ? { start: 'Getting started', overview: 'Overview', compare: 'Compared with others', guides: 'Guides', ref: 'Reference', design: 'Design', adrs: 'Decisions (ADRs)', security: 'Security review', perf: 'Performance' }
    : { start: 'Bắt đầu', overview: 'Tổng quan', compare: 'So sánh với công cụ khác', guides: 'Hướng dẫn', ref: 'Tham khảo', design: 'Thiết kế', adrs: 'Quyết định kiến trúc (ADR, tiếng Anh)', security: 'Đánh giá bảo mật (tiếng Anh)', perf: 'Hiệu năng (tiếng Anh)' }
  const guide = lang === 'en'
    ? [['quickstart', 'Quickstart'], ['workflows', 'Workflows'], ['policies', 'Policies'], ['packs', 'Packs'], ['consistency', 'Keeping agents consistent'], ['skills', 'Skills and MCP'], ['plugins', 'Plugins'], ['operations', 'Operations']]
    : [['quickstart', 'Bắt đầu nhanh'], ['workflows', 'Workflow'], ['policies', 'Chính sách'], ['packs', 'Pack'], ['consistency', 'Giữ agent nhất quán'], ['skills', 'Skill và MCP'], ['plugins', 'Plugin'], ['operations', 'Vận hành']]
  return [
    { text: t.start, items: [
      { text: t.overview, link: `/${lang}/` },
      { text: t.compare, link: `/${lang}/comparison` },
    ] },
    { text: t.guides, items: guide.map(([f, text]) => ({ text, link: `/${lang}/guide/${f}` })) },
    { text: t.ref, items: [
      { text: t.design, link: `/${lang}/DESIGN` },
      { text: t.security, link: '/security-review' },
      { text: t.perf, link: '/perf' },
      { text: t.adrs, collapsed: true, items: adrs() },
    ] },
  ]
}

const sidebarEn = sidebar('en')

export default defineConfig({
  title: 'Bloomery',
  description: 'Run AI agents through your delivery process, not around it.',
  srcDir: docs,
  base: process.env.SITE_BASE ?? '/bloomery/',
  cleanUrls: true,
  // Guides show addresses of a local server; every other link must resolve.
  ignoreDeadLinks: 'localhostLinks',
  lastUpdated: true,
  // Working documents stay on GitHub only (ADR 0034).
  srcExclude: ['PROGRESS.md', 'BACKLOG.md', 'ROADMAP.md', '**/IMPLEMENTATION_PLAN.md', 'adr/0000-template.md'],
  head: [['link', { rel: 'icon', type: 'image/svg+xml', href: `${process.env.SITE_BASE ?? '/bloomery/'}logo-mark.svg` }]],
  vite: {
    publicDir: `${docs}/assets`,
    resolve: { alias: [{ find: /^vue(\/.*)?$/, replacement: `${vueDir}$1` }] },
  },
  markdown: {
    theme: { light: 'github-light', dark: 'github-dark' },
    // Docs are plain Markdown read on GitHub too: `${{ inputs.x }}` in
    // inline code is text, not a Vue expression.
    config: (md) => {
      const inline = md.renderer.rules.code_inline!
      md.renderer.rules.code_inline = (tokens, idx, opts, env, self) =>
        inline(tokens, idx, opts, env, self).replace(/^<code/, '<code v-pre')
    },
  },
  locales: {
    root: {
      label: 'English', lang: 'en', link: '/en/',
      themeConfig: {
        nav: [
          { text: 'Quickstart', link: '/en/guide/quickstart' },
          { text: 'Guides', link: '/en/guide/workflows' },
          { text: 'Design', link: '/en/DESIGN' },
          { text: 'Compare', link: '/en/comparison' },
        ],
        editLink: { pattern: `${repo}/edit/main/docs/:path`, text: 'Edit this page on GitHub' },
      },
    },
    vi: {
      label: 'Tiếng Việt', lang: 'vi', link: '/vi/',
      themeConfig: {
        nav: [
          { text: 'Bắt đầu nhanh', link: '/vi/guide/quickstart' },
          { text: 'Hướng dẫn', link: '/vi/guide/workflows' },
          { text: 'Thiết kế', link: '/vi/DESIGN' },
          { text: 'So sánh', link: '/vi/comparison' },
        ],
        editLink: { pattern: `${repo}/edit/main/docs/:path`, text: 'Sửa trang này trên GitHub' },
        outline: { label: 'Trên trang này' },
        docFooter: { prev: 'Trang trước', next: 'Trang sau' },
        lastUpdated: { text: 'Cập nhật lần cuối' },
        darkModeSwitchLabel: 'Giao diện',
        sidebarMenuLabel: 'Mục lục',
        returnToTopLabel: 'Lên đầu trang',
        langMenuLabel: 'Đổi ngôn ngữ',
      },
    },
  },
  themeConfig: {
    logo: '/logo-mark.svg',
    socialLinks: [{ icon: 'github', link: repo }],
    sidebar: {
      '/en/': sidebarEn,
      '/vi/': sidebar('vi'),
      // English-only pages keep the English navigation.
      '/adr/': sidebarEn,
      '/security-review': sidebarEn,
      '/perf': sidebarEn,
    },
    outline: { level: [2, 3] },
    search: {
      provider: 'local',
      options: {
        locales: {
          vi: { translations: { button: { buttonText: 'Tìm kiếm', buttonAriaLabel: 'Tìm kiếm' },
            modal: { noResultsText: 'Không có kết quả cho', resetButtonTitle: 'Xóa', footer: { selectText: 'chọn', navigateText: 'di chuyển', closeText: 'đóng' } } } },
        },
      },
    },
    footer: { message: 'Apache-2.0', copyright: 'Bloomery contributors' },
  },
})
