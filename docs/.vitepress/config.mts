import { withMermaid } from 'vitepress-plugin-mermaid';

const base = process.env.DOCS_BASE || '/aura/';

export default withMermaid({
  title: 'Aura',
  description: 'Self-hosted personal AI agent powered by a single Go binary, SQLite durable runtime, and security-first ToolBroker.',
  base,
  lang: 'en-US',
  lastUpdated: false,
  head: [
    ['link', { rel: 'icon', type: 'image/svg+xml', href: `${base}logo.svg` }],
    ['meta', { name: 'theme-color', content: '#3b82f6' }],
  ],
  themeConfig: {
    logo: '/logo.svg',
    siteTitle: 'Aura',
    search: {
      provider: 'local',
    },
    nav: [
      { text: 'Getting Started', link: '/getting-started/installation' },
      { text: 'Architecture', link: '/architecture/overview' },
      {
        text: 'Clients',
        items: [
          { text: 'Web Workspace', link: '/clients/web-workspace' },
          { text: 'Desktop App', link: '/clients/desktop' },
          { text: 'Mobile App', link: '/clients/mobile' },
        ],
      },
      {
        text: 'Guides',
        items: [
          { text: 'Configuration', link: '/guides/configuration' },
          { text: 'Channels & Tools', link: '/guides/channels-and-tools' },
          { text: 'Multi-Node Mesh', link: '/guides/multi-node-mesh' },
        ],
      },
      {
        text: 'Reference',
        items: [
          { text: 'CLI Reference', link: '/reference/cli' },
          { text: 'Security Model', link: '/reference/security' },
        ],
      },
    ],
    sidebar: [
      {
        text: 'Getting Started',
        items: [
          { text: 'Installation', link: '/getting-started/installation' },
          { text: 'Quickstart', link: '/getting-started/quickstart' },
        ],
      },
      {
        text: 'Architecture',
        items: [
          { text: 'System Overview', link: '/architecture/overview' },
        ],
      },
      {
        text: 'First-Party Clients',
        items: [
          { text: 'Web Workspace', link: '/clients/web-workspace' },
          { text: 'Desktop App', link: '/clients/desktop' },
          { text: 'Mobile App', link: '/clients/mobile' },
        ],
      },
      {
        text: 'Guides',
        items: [
          { text: 'Configuration & Control Plane', link: '/guides/configuration' },
          { text: 'Channels & Tools', link: '/guides/channels-and-tools' },
          { text: 'Multi-Node Mesh & Device Nodes', link: '/guides/multi-node-mesh' },
        ],
      },
      {
        text: 'Reference',
        items: [
          { text: 'CLI Reference', link: '/reference/cli' },
          { text: 'Security & Containment', link: '/reference/security' },
        ],
      },
    ],
    socialLinks: [
      { icon: 'github', link: 'https://github.com/anggasct/aura' },
    ],
    footer: {
      message: 'Self-hosted personal AI agent.',
      copyright: 'Aura Documentation',
    },
    outline: {
      level: [2, 3],
    },
  },
  mermaid: {},
  mermaidPlugin: {
    class: 'mermaid',
  },
  vite: {
    build: {
      chunkSizeWarningLimit: 2000,
    },
  },
});
