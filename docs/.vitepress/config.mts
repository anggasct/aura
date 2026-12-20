import { withMermaid } from 'vitepress-plugin-mermaid';

const base = process.env.DOCS_BASE || '/aura/';

export default withMermaid({
  title: 'Aura',
  description:
    'Self-hosted personal AI agent powered by a single Go binary, SQLite durable runtime, unified clients, and a security-first ToolBroker.',
  base,
  lang: 'en-US',
  lastUpdated: false,
  head: [
    ['link', { rel: 'icon', type: 'image/svg+xml', href: `${base}logo.svg` }],
    ['meta', { name: 'theme-color', content: '#0B1020' }],
  ],
  themeConfig: {
    logo: '/logo.svg',
    siteTitle: 'Aura',
    search: {
      provider: 'local',
    },
    nav: [
      { text: 'Getting Started', link: '/getting-started/quickstart' },
      {
        text: 'Capabilities',
        items: [
          { text: 'Agent Core & Orchestration', link: '/capabilities/agent-core' },
          { text: 'Tools, Coding & Multimodal', link: '/capabilities/tools-and-coding' },
          { text: 'Memory, Knowledge & Evolution', link: '/capabilities/memory-and-evolution' },
        ],
      },
      {
        text: 'Clients & Channels',
        items: [
          { text: 'Web Workspace', link: '/clients/web-workspace' },
          { text: 'Desktop App', link: '/clients/desktop' },
          { text: 'Mobile App', link: '/clients/mobile' },
          { text: 'Channels, Webhooks & Broadcaster', link: '/clients/channels' },
          { text: 'Channels & Tools Matrix', link: '/guides/channels-and-tools' },
        ],
      },
      {
        text: 'Security',
        items: [
          { text: 'Security & Containment Model', link: '/reference/security' },
          { text: 'Constitution, Trust & Delegation', link: '/security/constitution-and-governance' },
          { text: 'Privacy, Edge AI & Ambient Bus', link: '/security/privacy-and-ambient' },
          { text: 'Multi-Node E2EE Mesh', link: '/guides/multi-node-mesh' },
        ],
      },
      {
        text: 'Operations',
        items: [
          { text: 'Zero-YAML Control Plane & Config', link: '/guides/configuration' },
          { text: 'Deployment, Health & Budgets', link: '/operations/deployment-and-ops' },
        ],
      },
      {
        text: 'Reference',
        items: [
          { text: 'System Architecture', link: '/architecture/overview' },
          { text: 'CLI Reference', link: '/reference/cli' },
        ],
      },
    ],
    sidebar: [
      {
        text: 'Getting Started',
        collapsed: false,
        items: [
          { text: 'Installation', link: '/getting-started/installation' },
          { text: 'Quickstart (Zero-YAML)', link: '/getting-started/quickstart' },
        ],
      },
      {
        text: 'Core Capabilities',
        collapsed: false,
        items: [
          { text: 'Agent Core & Orchestration', link: '/capabilities/agent-core' },
          { text: 'Tools, Coding & Multimodal', link: '/capabilities/tools-and-coding' },
          { text: 'Memory, Knowledge & Evolution', link: '/capabilities/memory-and-evolution' },
        ],
      },
      {
        text: 'Clients & Channels',
        collapsed: false,
        items: [
          { text: 'Web Workspace', link: '/clients/web-workspace' },
          { text: 'Desktop App (Tauri v2)', link: '/clients/desktop' },
          { text: 'Mobile App (Android & iOS)', link: '/clients/mobile' },
          { text: 'Channels, Webhooks & Broadcaster', link: '/clients/channels' },
          { text: 'Channels & Tools Matrix', link: '/guides/channels-and-tools' },
        ],
      },
      {
        text: 'Sovereignty & Security',
        collapsed: false,
        items: [
          { text: 'Security & Containment Model', link: '/reference/security' },
          { text: 'Constitution, Trust & Delegation', link: '/security/constitution-and-governance' },
          { text: 'Privacy, Edge AI & Ambient Bus', link: '/security/privacy-and-ambient' },
          { text: 'Multi-Node E2EE Mesh & Nodes', link: '/guides/multi-node-mesh' },
        ],
      },
      {
        text: 'Operations & Control Plane',
        collapsed: false,
        items: [
          { text: 'Zero-YAML Control Plane & Config', link: '/guides/configuration' },
          { text: 'Deployment, Health & Budgets', link: '/operations/deployment-and-ops' },
        ],
      },
      {
        text: 'Architecture & Reference',
        collapsed: false,
        items: [
          { text: 'System Architecture', link: '/architecture/overview' },
          { text: 'CLI Reference', link: '/reference/cli' },
        ],
      },
    ],
    socialLinks: [
      { icon: 'github', link: 'https://github.com/anggasct/aura' },
    ],
    footer: {
      message: 'Self-hosted personal AI agent. Released under the MIT License.',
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
