import { withMermaid } from 'vitepress-plugin-mermaid';

const base = process.env.DOCS_BASE || '/aura/';

export default withMermaid({
  title: 'Aura',
  description:
    'Your private, self-hosted personal AI assistant — run it on your own computer or server and use it from web, desktop, phone, and messaging apps.',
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
        text: 'Features',
        items: [
          { text: 'Assistant & Automation', link: '/capabilities/agent-core' },
          { text: 'Projects, Coding & Voice', link: '/capabilities/tools-and-coding' },
          { text: 'Saved Views & Pictures', link: '/guides/saved-views' },
          { text: 'Meetings (Consent-First Notes)', link: '/guides/meetings' },
          { text: 'Smart Home', link: '/guides/smart-home' },
          { text: 'Memory & Knowledge', link: '/capabilities/memory-and-evolution' },
        ],
      },
      {
        text: 'Apps & Channels',
        items: [
          { text: 'Web App', link: '/clients/web-workspace' },
          { text: 'Desktop App', link: '/clients/desktop' },
          { text: 'Aura Astral (Live Screen)', link: '/guides/aura-astral' },
          { text: 'Mobile App', link: '/clients/mobile' },
          { text: 'Messaging Channels & Notifications', link: '/clients/channels' },
          { text: 'Bots for Other People', link: '/guides/bots-for-other-people' },
          { text: 'Supported Channels & Tools', link: '/guides/channels-and-tools' },
          { text: 'Connecting Google Workspace Apps', link: '/guides/connect-google' },
        ],
      },
      {
        text: 'Safety & Privacy',
        items: [
          { text: 'Safety & Permissions', link: '/reference/security' },
          { text: 'Owner Rules & Approvals', link: '/security/constitution-and-governance' },
          { text: 'Buying Things', link: '/guides/buying' },
          { text: 'Privacy, Local AI & Smart Home', link: '/security/privacy-and-ambient' },
          { text: 'Sync & Connected Devices', link: '/guides/multi-node-mesh' },
          { text: 'Public Encrypted Relay', link: '/guides/public-relay' },
        ],
      },
      {
        text: 'Setup & Operations',
        items: [
          { text: 'Settings & Configuration', link: '/guides/configuration' },
          { text: 'Backups & Going Back', link: '/operations/backups-and-restore' },
          { text: 'If Something Happens to You', link: '/guides/if-something-happens' },
          { text: 'Running & Maintaining Aura', link: '/operations/deployment-and-ops' },
        ],
      },
      {
        text: 'Reference',
        items: [
          { text: 'How Aura Works', link: '/architecture/overview' },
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
          { text: 'Quickstart', link: '/getting-started/quickstart' },
        ],
      },
      {
        text: 'Features',
        collapsed: false,
        items: [
          { text: 'Assistant & Automation', link: '/capabilities/agent-core' },
          { text: 'Projects, Coding & Voice', link: '/capabilities/tools-and-coding' },
          { text: 'Saved Views & Pictures', link: '/guides/saved-views' },
          { text: 'Meetings (Consent-First Notes)', link: '/guides/meetings' },
          { text: 'Smart Home', link: '/guides/smart-home' },
          { text: 'Memory & Knowledge', link: '/capabilities/memory-and-evolution' },
        ],
      },
      {
        text: 'Apps & Channels',
        collapsed: false,
        items: [
          { text: 'Web App', link: '/clients/web-workspace' },
          { text: 'Desktop App', link: '/clients/desktop' },
          { text: 'Aura Astral (Live Screen)', link: '/guides/aura-astral' },
          { text: 'Mobile App', link: '/clients/mobile' },
          { text: 'Messaging Channels & Notifications', link: '/clients/channels' },
          { text: 'Bots for Other People', link: '/guides/bots-for-other-people' },
          { text: 'Supported Channels & Tools', link: '/guides/channels-and-tools' },
          { text: 'Connecting Google Workspace Apps', link: '/guides/connect-google' },
        ],
      },
      {
        text: 'Safety & Privacy',
        collapsed: false,
        items: [
          { text: 'Safety & Permissions', link: '/reference/security' },
          { text: 'Owner Rules & Approvals', link: '/security/constitution-and-governance' },
          { text: 'Buying Things', link: '/guides/buying' },
          { text: 'Privacy, Local AI & Smart Home', link: '/security/privacy-and-ambient' },
          { text: 'Sync & Connected Devices', link: '/guides/multi-node-mesh' },
          { text: 'Public Encrypted Relay', link: '/guides/public-relay' },
        ],
      },
      {
        text: 'Setup & Operations',
        collapsed: false,
        items: [
          { text: 'Settings & Configuration', link: '/guides/configuration' },
          { text: 'Backups & Going Back', link: '/operations/backups-and-restore' },
          { text: 'If Something Happens to You', link: '/guides/if-something-happens' },
          { text: 'Running & Maintaining Aura', link: '/operations/deployment-and-ops' },
        ],
      },
      {
        text: 'Reference',
        collapsed: false,
        items: [
          { text: 'How Aura Works', link: '/architecture/overview' },
          { text: 'CLI Reference', link: '/reference/cli' },
        ],
      },
    ],
    socialLinks: [
      { icon: 'github', link: 'https://github.com/anggasct/aura' },
    ],
    footer: {
      message: 'Self-hosted personal AI assistant. Released under the MIT License.',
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
