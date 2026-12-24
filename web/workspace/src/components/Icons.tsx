import { useId, type SVGProps } from 'react';

type IconProps = SVGProps<SVGSVGElement> & { size?: number };

function BaseIcon({ size = 18, children, ...props }: IconProps) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.65}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      {...props}
    >
      {children}
    </svg>
  );
}

export function PuzzleIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M19.4 12.9c0-1.1-.9-2-2-2h-1.4V7.5a2 2 0 0 0-2-2h-3.4V4.1a2 2 0 1 0-4 0v1.4H4.5a2 2 0 0 0-2 2v3.1h1.4a2 2 0 1 1 0 4H2.5v3.4a2 2 0 0 0 2 2h3.4v-1.4a2 2 0 1 1 4 0V20h3.4a2 2 0 0 0 2-2v-3.1h1.4c1.1 0 2-.9 2-2z" />
    </BaseIcon>
  );
}

export function CpuIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <rect x="6" y="6" width="12" height="12" rx="2" />
      <rect x="9.5" y="9.5" width="5" height="5" rx="0.75" />
      <path d="M9 2v4M15 2v4M9 18v4M15 18v4M2 9h4M2 15h4M18 9h4M18 15h4" />
    </BaseIcon>
  );
}

export function UsersIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <circle cx="9" cy="8" r="3.5" />
      <path d="M2.5 20a6.5 6.5 0 0 1 13 0" />
      <circle cx="17" cy="9" r="2.5" />
      <path d="M16.5 14.5a5 5 0 0 1 5 5" />
    </BaseIcon>
  );
}

export function KeyVaultIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <circle cx="8" cy="14" r="4" />
      <path d="M11 11l9-9M16 6l2.5 2.5M18.5 3.5L21 6" />
    </BaseIcon>
  );
}

export function RadioIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <circle cx="12" cy="12" r="2" />
      <path d="M8.5 8.5a5 5 0 0 0 0 7M15.5 8.5a5 5 0 0 1 0 7M5.5 5.5a9.2 9.2 0 0 0 0 13M18.5 5.5a9.2 9.2 0 0 1 0 13" />
    </BaseIcon>
  );
}

export function ShieldLockIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M12 3l7 3v5.5c0 4.5-3 8.2-7 9.5-4-1.3-7-5-7-9.5V6l7-3z" />
      <rect x="9.5" y="11" width="5" height="4" rx="1" />
      <path d="M10.5 11V9.5a1.5 1.5 0 0 1 3 0V11" />
    </BaseIcon>
  );
}

export function ClockBellIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <circle cx="12" cy="12" r="9" />
      <path d="M12 7v5l3.5 2" />
    </BaseIcon>
  );
}

export function SlidersIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M4 7h16M4 12h16M4 17h16" />
      <circle cx="9" cy="7" r="2" fill="var(--bg-surface)" />
      <circle cx="15" cy="12" r="2" fill="var(--bg-surface)" />
      <circle cx="10" cy="17" r="2" fill="var(--bg-surface)" />
    </BaseIcon>
  );
}

export function HistoryIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M3 12a9 9 0 1 0 3-6.7L3 8" />
      <path d="M3 3v5h5M12 7v5l3 2" />
    </BaseIcon>
  );
}

export function FingerprintIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M12 10a2 2 0 0 0-2 2c0 2.5-.5 5-1.5 7M14 12c0 2.8-.6 5.5-1.8 8M7.5 11.5a4.5 4.5 0 0 1 9 0c0 3-.6 6-1.8 8.5M5 12a7 7 0 0 1 14 0" />
    </BaseIcon>
  );
}

export function AlertTriangleIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M10.3 3.9L1.8 18.5A2 2 0 0 0 3.5 21.5h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z" />
      <path d="M12 9v4M12 17h.01" />
    </BaseIcon>
  );
}

export function CheckCircleIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <circle cx="12" cy="12" r="9" />
      <path d="M8.5 12.5l2.5 2.5 4.5-5" />
    </BaseIcon>
  );
}

export function LockIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <rect x="5" y="11" width="14" height="10" rx="2" />
      <path d="M8 11V7a4 4 0 0 1 8 0v4" />
    </BaseIcon>
  );
}

export function SunIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <circle cx="12" cy="12" r="4" />
      <path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" />
    </BaseIcon>
  );
}

export function MoonIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z" />
    </BaseIcon>
  );
}

export function DownloadIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M12 3v12M7 10l5 5 5-5M4 20h16" />
    </BaseIcon>
  );
}

export function UploadIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M12 15V3M7 8l5-5 5 5M4 20h16" />
    </BaseIcon>
  );
}

export function ServerNodeIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <rect x="3" y="4" width="18" height="6" rx="1.5" />
      <rect x="3" y="14" width="18" height="6" rx="1.5" />
      <path d="M7 7h.01M7 17h.01" />
    </BaseIcon>
  );
}

export function GlobeIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <circle cx="12" cy="12" r="9" />
      <path d="M3 12h18M12 3a14 14 0 0 1 0 18M12 3a14 14 0 0 0 0 18" />
    </BaseIcon>
  );
}

export function RefreshIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M21 12a9 9 0 0 1-15.4 6.4M3 12a9 9 0 0 1 15.4-6.4M18 2v4h-4M6 22v-4h4" />
    </BaseIcon>
  );
}

export function PlusIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M12 5v14M5 12h14" />
    </BaseIcon>
  );
}

export function TrashIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M3 6h18M8 6V4h8v2M6 6l1 14h10l1-14" />
    </BaseIcon>
  );
}

export function MessageSquareIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
    </BaseIcon>
  );
}

export function ActivityIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M22 12h-4l-3 9L9 3l-3 9H2" />
    </BaseIcon>
  );
}

export function LayoutIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <rect x="3" y="3" width="18" height="18" rx="2" />
      <path d="M3 9h18M9 21V9" />
    </BaseIcon>
  );
}

export function InboxIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M22 12h-6l-2 3h-4l-2-3H2" />
      <path d="M5.4 5.1L2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.4-6.9A2 2 0 0 0 16.8 4H7.2a2 2 0 0 0-1.8 1.1z" />
    </BaseIcon>
  );
}

export function SettingsIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <circle cx="12" cy="12" r="3" />
      <path d="M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 0 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 0 1-4 0v-.1a1.7 1.7 0 0 0-1-1.5 1.7 1.7 0 0 0-1.8.3l-.1.1a2 2 0 0 1-2.8-2.8l.1-.1a1.7 1.7 0 0 0 .3-1.8 1.7 1.7 0 0 0-1.5-1H3a2 2 0 0 1 0-4h.1a1.7 1.7 0 0 0 1.5-1 1.7 1.7 0 0 0-.3-1.8l-.1-.1a2 2 0 0 1 2.8-2.8l.1.1a1.7 1.7 0 0 0 1.8.3h.1a1.7 1.7 0 0 0 1-1.5V3a2 2 0 0 1 4 0v.1a1.7 1.7 0 0 0 1 1.5 1.7 1.7 0 0 0 1.8-.3l.1-.1a2 2 0 0 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0-.3 1.8v.1a1.7 1.7 0 0 0 1.5 1H21a2 2 0 0 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z" />
    </BaseIcon>
  );
}

export function SendIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M22 2L11 13M22 2l-7 20-4-9-9-4 20-7z" />
    </BaseIcon>
  );
}

export function StopCircleIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <circle cx="12" cy="12" r="9" />
      <rect x="9" y="9" width="6" height="6" rx="1" />
    </BaseIcon>
  );
}

export function PaperclipIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M21.4 11.1l-9.2 9.2a6 6 0 0 1-8.5-8.5l9.2-9.2a4 4 0 1 1 5.7 5.7l-9.2 9.2a2 2 0 1 1-2.8-2.8l8.5-8.5" />
    </BaseIcon>
  );
}

export function MicIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <rect x="9" y="2" width="6" height="11" rx="3" />
      <path d="M5 10a7 7 0 0 0 14 0M12 17v5M8 22h8" />
    </BaseIcon>
  );
}

export function MicOffIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M2 2l20 20M9 9v1a3 3 0 0 0 5.1 2.1M15 9.3V5a3 3 0 0 0-5.7-1.3M17 16.9A7 7 0 0 1 5 10M12 17v5M8 22h8" />
    </BaseIcon>
  );
}

export function PanelRightIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <rect x="3" y="3" width="18" height="18" rx="2" />
      <path d="M15 3v18" />
    </BaseIcon>
  );
}

export function SidebarIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <rect x="3" y="3" width="18" height="18" rx="2" />
      <path d="M9 3v18" />
    </BaseIcon>
  );
}

export function FolderIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
    </BaseIcon>
  );
}

export function FileCodeIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
      <path d="M14 2v6h6M10 13l-2 2 2 2M14 13l2 2-2 2" />
    </BaseIcon>
  );
}

export function GitBranchIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <circle cx="6" cy="6" r="3" />
      <circle cx="18" cy="6" r="3" />
      <circle cx="6" cy="18" r="3" />
      <path d="M6 9v6M18 9a9 9 0 0 1-9 9" />
    </BaseIcon>
  );
}

export function TerminalIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M4 17l6-6-6-6M12 19h8" />
    </BaseIcon>
  );
}

export function XIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M18 6L6 18M6 6l12 12" />
    </BaseIcon>
  );
}

export function EditIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M12 20h9M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4 12.5-12.5z" />
    </BaseIcon>
  );
}

export function CopyIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <rect x="9" y="9" width="13" height="13" rx="2" />
      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
    </BaseIcon>
  );
}

export function LogOutIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4M16 17l5-5-5-5M21 12H9" />
    </BaseIcon>
  );
}

export function QrCodeIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <rect x="3" y="3" width="7" height="7" rx="1" />
      <rect x="14" y="3" width="7" height="7" rx="1" />
      <rect x="3" y="14" width="7" height="7" rx="1" />
      <path d="M14 14h3v3h-3zM18 18h3v3h-3zM14 20h1M20 14h1" />
    </BaseIcon>
  );
}

export function ShieldAlertIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M12 3l7 3v5.5c0 4.5-3 8.2-7 9.5-4-1.3-7-5-7-9.5V6l7-3z" />
      <path d="M12 8v4M12 16h.01" />
    </BaseIcon>
  );
}

export function CodeIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M16 18l6-6-6-6M8 6l-6 6 6 6" />
    </BaseIcon>
  );
}

export function BookOpenIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M2 3h6a4 4 0 0 1 4 4v14a3 3 0 0 0-3-3H2z" />
      <path d="M22 3h-6a4 4 0 0 0-4 4v14a3 3 0 0 1 3-3h7z" />
    </BaseIcon>
  );
}

export function LayersIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M12 2L2 7l10 5 10-5-10-5z" />
      <path d="M2 17l10 5 10-5" />
      <path d="M2 12l10 5 10-5" />
    </BaseIcon>
  );
}

export function PinIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M12 17v5" />
      <path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V17h14v-1.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V6a1 1 0 0 1 1-1V3H8v2a1 1 0 0 1 1 1v4.76z" />
    </BaseIcon>
  );
}

export function ChevronRightIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M9 18l6-6-6-6" />
    </BaseIcon>
  );
}

export function ChevronDownIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M6 9l6 6 6-6" />
    </BaseIcon>
  );
}

export function FolderPlusIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
      <path d="M12 11v6M9 14h6" />
    </BaseIcon>
  );
}

export function ArchiveIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <rect x="2" y="4" width="20" height="5" rx="1" />
      <path d="M4 9v9a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9" />
      <path d="M10 13h4" />
    </BaseIcon>
  );
}

export function ArrowRightLeftIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M16 3l4 4-4 4" />
      <path d="M20 7H4" />
      <path d="M8 21l-4-4 4-4" />
      <path d="M4 17h16" />
    </BaseIcon>
  );
}

export function SparklesIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M12 3l1.9 5.1L19 10l-5.1 1.9L12 17l-1.9-5.1L5 10l5.1-1.9L12 3z" />
      <path d="M19 16l.9 2.1L22 19l-2.1.9L19 22l-.9-2.1L16 19l2.1-.9L19 16z" />
    </BaseIcon>
  );
}

export function WrenchIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z" />
    </BaseIcon>
  );
}

export function HeartPulseIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M19.5 12.572l-7.5 7.428l-7.5 -7.428a5 5 0 1 1 7.5 -6.566a5 5 0 1 1 7.5 6.572" />
      <path d="M7 12h2l1.5 -3l2 6l1.5 -3h2" />
    </BaseIcon>
  );
}

export function VolumeIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5" />
      <path d="M15.54 8.46a5 5 0 0 1 0 7.07M19.07 4.93a10 10 0 0 1 0 14.14" />
    </BaseIcon>
  );
}

export function MonitorSmartphoneIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <path d="M18 8V6a2 2 0 0 0-2-2H4a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h8" />
      <path d="M10 19v-3.96 3.15" />
      <path d="M7 19h5" />
      <rect width="6" height="10" x="16" y="12" rx="1.5" />
    </BaseIcon>
  );
}

export function SmartphoneIcon(props: IconProps) {
  return (
    <BaseIcon {...props}>
      <rect width="14" height="20" x="5" y="2" rx="2" />
      <path d="M12 18h.01" />
    </BaseIcon>
  );
}

export function AuraBrandMark({ size = 32, ...props }: IconProps) {
  const uid = useId().replace(/:/g, '');
  const bgId = `aura-bg-${uid}`;
  const sheenId = `aura-sheen-${uid}`;
  const glow1Id = `aura-glow-1-${uid}`;
  const glow2Id = `aura-glow-2-${uid}`;
  const rimId = `aura-rim-${uid}`;
  const leftOuterId = `aura-left-outer-${uid}`;
  const leftInnerId = `aura-left-inner-${uid}`;
  const leftBaseTopId = `aura-left-base-top-${uid}`;
  const leftBaseBotId = `aura-left-base-bot-${uid}`;
  const rightOuterId = `aura-right-outer-${uid}`;
  const rightInnerId = `aura-right-inner-${uid}`;
  const rightBaseTopId = `aura-right-base-top-${uid}`;
  const rightBaseBotId = `aura-right-base-bot-${uid}`;
  const shadowId = `aura-shadow-${uid}`;
  const tileClipId = `aura-tile-clip-${uid}`;
  const deltaClipId = `aura-delta-clip-${uid}`;

  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 64 64"
      fill="none"
      aria-hidden="true"
      {...props}
    >
      <defs>
        <linearGradient id={bgId} x1="4" y1="4" x2="60" y2="60" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#18181B" />
          <stop offset="52%" stopColor="#0A0A0B" />
          <stop offset="100%" stopColor="#050506" />
        </linearGradient>
        <radialGradient id={sheenId} cx="17" cy="12" r="40" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#3F3F46" stopOpacity="0.48" />
          <stop offset="100%" stopColor="#3F3F46" stopOpacity="0" />
        </radialGradient>
        <radialGradient id={glow1Id} cx="39" cy="24" r="24" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#FFFFFF" stopOpacity="0.28" />
          <stop offset="55%" stopColor="#FFFFFF" stopOpacity="0.09" />
          <stop offset="100%" stopColor="#FFFFFF" stopOpacity="0" />
        </radialGradient>
        <radialGradient id={glow2Id} cx="44" cy="39" r="22" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#A1A1AA" stopOpacity="0.30" />
          <stop offset="60%" stopColor="#A1A1AA" stopOpacity="0.08" />
          <stop offset="100%" stopColor="#A1A1AA" stopOpacity="0" />
        </radialGradient>
        <linearGradient id={rimId} x1="4" y1="4" x2="60" y2="60" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#FFFFFF" stopOpacity="0.19" />
          <stop offset="50%" stopColor="#FFFFFF" stopOpacity="0.06" />
          <stop offset="100%" stopColor="#D4D4D8" stopOpacity="0.16" />
        </linearGradient>
        <linearGradient id={leftOuterId} x1="32" y1="13" x2="14" y2="44" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#71717A" />
          <stop offset="48%" stopColor="#3F3F46" />
          <stop offset="100%" stopColor="#27272A" />
        </linearGradient>
        <linearGradient id={leftInnerId} x1="32" y1="18" x2="21" y2="41" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#52525B" />
          <stop offset="100%" stopColor="#18181B" />
        </linearGradient>
        <linearGradient id={leftBaseTopId} x1="15" y1="39" x2="31" y2="39" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#3F3F46" />
          <stop offset="100%" stopColor="#52525B" />
        </linearGradient>
        <linearGradient id={leftBaseBotId} x1="14" y1="44" x2="32" y2="44" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#1F1F23" />
          <stop offset="100%" stopColor="#2E2E33" />
        </linearGradient>
        <linearGradient id={rightOuterId} x1="32" y1="13" x2="50" y2="44" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#FFFFFF" />
          <stop offset="32%" stopColor="#F4F4F5" />
          <stop offset="68%" stopColor="#D4D4D8" />
          <stop offset="100%" stopColor="#A1A1AA" />
        </linearGradient>
        <linearGradient id={rightInnerId} x1="32" y1="18" x2="43" y2="41" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#E4E4E7" />
          <stop offset="52%" stopColor="#A1A1AA" />
          <stop offset="100%" stopColor="#71717A" />
        </linearGradient>
        <linearGradient id={rightBaseTopId} x1="32" y1="39" x2="49" y2="39" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#E4E4E7" />
          <stop offset="55%" stopColor="#D4D4D8" />
          <stop offset="100%" stopColor="#F4F4F5" />
        </linearGradient>
        <linearGradient id={rightBaseBotId} x1="33" y1="44" x2="50" y2="44" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#A1A1AA" />
          <stop offset="52%" stopColor="#71717A" />
          <stop offset="100%" stopColor="#8C8C96" />
        </linearGradient>
        <filter id={shadowId} x="-20%" y="-20%" width="140%" height="140%">
          <feGaussianBlur in="SourceAlpha" stdDeviation="1.9" />
          <feOffset dx="0" dy="2.2" result="offsetblur" />
          <feComponentTransfer>
            <feFuncA type="linear" slope="0.48" />
          </feComponentTransfer>
          <feMerge>
            <feMergeNode />
            <feMergeNode in="SourceGraphic" />
          </feMerge>
        </filter>
        <clipPath id={tileClipId}>
          <rect x="4" y="4" width="56" height="56" rx="15" />
        </clipPath>
        <clipPath id={deltaClipId}>
          <path d="M30.18 15.16 C30.98 13.78 33.02 13.78 33.82 15.16 L49.55 42.16 C50.35 43.54 49.35 45.28 47.74 45.28 L16.26 45.28 C14.65 45.28 13.65 43.54 14.45 42.16 Z" />
        </clipPath>
      </defs>
      <g clipPath={`url(#${tileClipId})`}>
        <rect x="4" y="4" width="56" height="56" rx="15" fill={`url(#${bgId})`} />
        <rect x="4" y="4" width="56" height="56" rx="15" fill={`url(#${sheenId})`} />
        <rect x="4" y="4" width="56" height="56" rx="15" fill={`url(#${glow1Id})`} />
        <rect x="4" y="4" width="56" height="56" rx="15" fill={`url(#${glow2Id})`} />
      </g>
      <rect x="4.5" y="4.5" width="55" height="55" rx="14.5" stroke={`url(#${rimId})`} strokeWidth="1" />
      <g filter={`url(#${shadowId})`}>
        <g clipPath={`url(#${deltaClipId})`}>
          <polygon points="32,12.5 12.6,45.8 18.8,42.2 32,19.6" fill={`url(#${leftOuterId})`} />
          <polygon points="32,19.6 18.8,42.2 23.6,39.4 32,25.0" fill={`url(#${leftInnerId})`} />
          <polygon points="18.8,42.2 23.6,39.4 29.7,39.4 30.8,42.2" fill={`url(#${leftBaseTopId})`} />
          <polygon points="12.6,45.8 18.8,42.2 30.8,42.2 32.0,45.8" fill={`url(#${leftBaseBotId})`} />
          <polygon points="32,12.5 51.4,45.8 45.2,42.2 32,19.6" fill={`url(#${rightOuterId})`} />
          <polygon points="32,19.6 45.2,42.2 40.4,39.4 32,25.0" fill={`url(#${rightInnerId})`} />
          <polygon points="45.2,42.2 40.4,39.4 32.6,39.4 33.7,42.2" fill={`url(#${rightBaseTopId})`} />
          <polygon points="51.4,45.8 45.2,42.2 33.7,42.2 34.9,45.8" fill={`url(#${rightBaseBotId})`} />
          <polyline points="32,19.6 18.8,42.2 30.7,42.2" stroke="#FFFFFF" strokeOpacity="0.18" strokeWidth="0.45" strokeLinejoin="round" fill="none" />
          <polyline points="32,25.0 23.6,39.4 29.6,39.4" stroke="#FFFFFF" strokeOpacity="0.15" strokeWidth="0.4" strokeLinejoin="round" fill="none" />
          <polyline points="32,19.6 45.2,42.2 33.8,42.2" stroke="#FFFFFF" strokeOpacity="0.42" strokeWidth="0.45" strokeLinejoin="round" fill="none" />
          <polyline points="32,25.0 40.4,39.4 32.7,39.4" stroke="#FFFFFF" strokeOpacity="0.30" strokeWidth="0.4" strokeLinejoin="round" fill="none" />
          <line x1="32" y1="13.5" x2="32" y2="25.0" stroke="#FFFFFF" strokeOpacity="0.34" strokeWidth="0.4" strokeLinecap="round" />
        </g>
      </g>
    </svg>
  );
}
