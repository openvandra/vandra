import {
  ApiIcon,
  ChatGptIcon,
  ClaudeIcon,
  DeepseekIcon,
  KimiAiIcon,
  RouteIcon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { useId } from "react";
import { type Vendor, vendorForProvider } from "./vendor.ts";

// GeminiSparkle draws the four-colour Google Gemini star mark, scoped per
// instance with useId so multiple icons on the page never share SVG clip IDs.
function GeminiSparkle({ className }: { className?: string }) {
  const clip = useId();
  const blueRed = useId();
  const yellowGreen = useId();
  return (
    <svg width={24} height={24} viewBox="0 0 24 24" aria-hidden="true" className={className}>
      <defs>
        <clipPath id={clip}>
          <path d="M12 1.5C12.3 7.3 16.7 11.7 22.5 12C16.7 12.3 12.3 16.7 12 22.5C11.7 16.7 7.3 12.3 1.5 12C7.3 11.7 11.7 7.3 12 1.5Z" />
        </clipPath>
        <linearGradient id={blueRed} x1="0%" y1="0%" x2="100%" y2="100%">
          <stop offset="0%" stopColor="#EA4335" />
          <stop offset="50%" stopColor="#4285F4" />
          <stop offset="100%" stopColor="#34A853" />
        </linearGradient>
        <radialGradient id={yellowGreen} cx="20%" cy="72%" r="65%">
          <stop offset="0%" stopColor="#FBBC05" />
          <stop offset="55%" stopColor="#FBBC05" stopOpacity="0.85" />
          <stop offset="100%" stopColor="#34A853" stopOpacity="0" />
        </radialGradient>
      </defs>
      <g clipPath={`url(#${clip})`}>
        <rect x="0" y="0" width="24" height="24" fill={`url(#${blueRed})`} />
        <rect x="0" y="0" width="24" height="24" fill={`url(#${yellowGreen})`} />
        <circle cx="5.5" cy="5.5" r="7.5" fill="#EA4335" fillOpacity="0.85" />
        <circle cx="19" cy="6.5" r="7.5" fill="#4285F4" fillOpacity="0.9" />
        <circle cx="17.5" cy="18.5" r="7" fill="#34A853" fillOpacity="0.85" />
      </g>
    </svg>
  );
}

function AlibabaMark({ className }: { className?: string }) {
  return (
    <svg
      width={24}
      height={24}
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className={className}
    >
      <path
        d="M6.5 6.5H5A3 3 0 0 0 2 9.5v5a3 3 0 0 0 3 3h1.5M17.5 6.5H19a3 3 0 0 1 3 3v5a3 3 0 0 1-3 3h-1.5M8.5 12h7"
        stroke="#FF6A00"
        strokeWidth="2.4"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function AmazonMark({ className }: { className?: string }) {
  return (
    <svg
      width={24}
      height={24}
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className={className}
    >
      <path
        d="M3.5 14.5C6.8 17.5 11.4 18.8 16.5 17.4C17.8 17 19 16.4 20 15.6"
        stroke="#FF9900"
        strokeWidth="2.3"
        strokeLinecap="round"
      />
      <path
        d="M17.2 14.6L20.8 14.9L19.6 18.3"
        stroke="#FF9900"
        strokeWidth="2.1"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <path
        d="M9 12.2V8.9C9 7.3 10.2 6.2 12 6.2C13.8 6.2 15 7.3 15 8.9V12.5M15 9.7C14.1 9.1 13 8.9 11.7 9.1C10.1 9.3 9 10.1 9 11.2C9 12.3 10 13 11.4 13C12.9 13 14.2 12.2 15 11.1"
        stroke="currentColor"
        strokeWidth="2"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function ByteDanceMark({ className }: { className?: string }) {
  return (
    <svg width={24} height={24} viewBox="0 0 24 24" aria-hidden="true" className={className}>
      <rect x="3" y="6.5" width="3.2" height="11.5" rx="1.2" fill="#325AB4" />
      <rect x="8" y="10.5" width="3.2" height="7.5" rx="1.2" fill="#3C8CFF" />
      <rect x="13" y="8" width="3.2" height="10" rx="1.2" fill="#00B5E2" />
      <rect x="18" y="4.5" width="3.2" height="15" rx="1.2" fill="#00D2C6" />
    </svg>
  );
}

function MiniMaxMark({ className }: { className?: string }) {
  const grad = useId();
  return (
    <svg width={24} height={24} viewBox="0 0 24 24" aria-hidden="true" className={className}>
      <defs>
        <linearGradient id={grad} x1="0%" y1="0%" x2="100%" y2="100%">
          <stop offset="0%" stopColor="#FF5A4E" />
          <stop offset="100%" stopColor="#E11D74" />
        </linearGradient>
      </defs>
      <path
        d="M3.5 16.5V7.5L8.2 12.6L12 8.4L15.8 12.6L20.5 7.5V16.5"
        fill="none"
        stroke={`url(#${grad})`}
        strokeWidth="2.4"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function XaiMark({ className }: { className?: string }) {
  return (
    <svg width={24} height={24} viewBox="0 0 24 24" aria-hidden="true" className={className}>
      <path
        d="M4.2 19.5L13.4 4.5H16.6L7.4 19.5H4.2ZM16.8 4.5H19.8V19.5H16.8V4.5ZM4.2 9.5H7.4L10.3 14.3L8.7 16.9L4.2 9.5Z"
        fill="currentColor"
      />
    </svg>
  );
}

function ZhipuMark({ className }: { className?: string }) {
  return (
    <svg
      width={24}
      height={24}
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className={className}
    >
      <path
        d="M5 6.5H19L5 17.5H19"
        stroke="#3859FF"
        strokeWidth="2.5"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function MistralMark({ className }: { className?: string }) {
  return (
    <svg width={24} height={24} viewBox="0 0 24 24" aria-hidden="true" className={className}>
      <rect x="3" y="4" width="4" height="3.2" fill="#FFD800" />
      <rect x="17" y="4" width="4" height="3.2" fill="#FFD800" />
      <rect x="3" y="7.2" width="7.2" height="3.2" fill="#FFAF00" />
      <rect x="13.8" y="7.2" width="7.2" height="3.2" fill="#FFAF00" />
      <rect x="3" y="10.4" width="18" height="3.2" fill="#FF8205" />
      <rect x="3" y="13.6" width="4" height="3.2" fill="#FA500F" />
      <rect x="10" y="13.6" width="4" height="3.2" fill="#FA500F" />
      <rect x="17" y="13.6" width="4" height="3.2" fill="#FA500F" />
      <rect x="3" y="16.8" width="4" height="3.2" fill="#E10500" />
      <rect x="17" y="16.8" width="4" height="3.2" fill="#E10500" />
    </svg>
  );
}

function MetaMark({ className }: { className?: string }) {
  return (
    <svg
      width={24}
      height={24}
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className={className}
    >
      <path
        d="M4.2 15.8C2.8 14.3 3.2 10.1 5.6 8.2C7.4 6.8 9.4 7.8 11.4 10.8L12.6 12.6C14.6 15.6 16.6 16.6 18.4 15.2C20.8 13.3 21.2 9.1 19.8 7.6C18.4 6.1 16.2 7.2 14.2 10.2L12.6 12.6C10.6 15.6 7.8 17.5 5.6 16.7C5 16.5 4.5 16.2 4.2 15.8Z"
        stroke="#0081FB"
        strokeWidth="2.2"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function NvidiaMark({ className }: { className?: string }) {
  return (
    <svg
      width={24}
      height={24}
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className={className}
    >
      <path
        d="M2.5 12C4.8 8.3 8.1 6.5 12 6.5C15.9 6.5 19.2 8.3 21.5 12C19.2 15.7 15.9 17.5 12 17.5C8.1 17.5 4.8 15.7 2.5 12Z"
        stroke="#76B900"
        strokeWidth="2.2"
        strokeLinejoin="round"
      />
      <circle cx="12" cy="12" r="2.6" fill="#76B900" />
    </svg>
  );
}

// Inline style keeps brand colours intact inside triggers and menu rows
// whose CSS rules set a muted currentColor on descendants.
const coloredIcon = (icon: typeof ClaudeIcon, color: string, className?: string) => (
  <HugeiconsIcon icon={icon} strokeWidth={2} style={{ color }} className={className} />
);

// VendorIcon renders a vendor's coloured brand mark.
export function VendorIcon({ vendor, className }: { vendor: Vendor; className?: string }) {
  switch (vendor) {
    case "anthropic":
      return coloredIcon(ClaudeIcon, "#D97757", className);
    case "google":
      return <GeminiSparkle {...(className ? { className } : {})} />;
    case "openai":
      return coloredIcon(ChatGptIcon, "#10A37F", className);
    case "deepseek":
      return coloredIcon(DeepseekIcon, "#4D6BFE", className);
    case "moonshot":
      return coloredIcon(KimiAiIcon, "#2563EB", className);
    case "openrouter":
      return coloredIcon(RouteIcon, "#6366F1", className);
    case "alibaba":
      return <AlibabaMark {...(className ? { className } : {})} />;
    case "amazon":
      return <AmazonMark {...(className ? { className } : {})} />;
    case "bytedance":
      return <ByteDanceMark {...(className ? { className } : {})} />;
    case "minimax":
      return <MiniMaxMark {...(className ? { className } : {})} />;
    case "xai":
      return <XaiMark {...(className ? { className } : {})} />;
    case "zhipu":
      return <ZhipuMark {...(className ? { className } : {})} />;
    case "mistral":
      return <MistralMark {...(className ? { className } : {})} />;
    case "meta":
      return <MetaMark {...(className ? { className } : {})} />;
    case "nvidia":
      return <NvidiaMark {...(className ? { className } : {})} />;
  }
}

// ProviderIcon renders a catalogued provider's brand mark, falling back to
// the generic API glyph for custom endpoints.
export function ProviderIcon({ id, className }: { id?: string | undefined; className?: string }) {
  const vendor = vendorForProvider(id);
  if (vendor) return <VendorIcon vendor={vendor} {...(className ? { className } : {})} />;
  return <HugeiconsIcon icon={ApiIcon} strokeWidth={2} className={className} />;
}
