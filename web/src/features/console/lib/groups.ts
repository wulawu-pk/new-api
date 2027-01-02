/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
/**
 * Short names and one-line notes for peroai's groups, shared by the console
 * pages (key picker, model plaza, logs). The same wording is used on the
 * landing page (deploy/site/beta/index.html `META`). Values are i18n keys;
 * groups missing here fall back to the server description, then the key.
 */
export type GroupMeta = { nameKey: string; noteKey: string }

export const GROUP_META: Record<string, GroupMeta> = {
  'gpt-pro': {
    nameKey: 'GPT Enterprise',
    noteKey: 'The stable GPT group.',
  },
  'gpt-promax': {
    nameKey: 'GPT ProMax',
    noteKey: 'The fastest GPT group.',
  },
  'gpt-ultra': {
    nameKey: 'GPT Ultra',
    noteKey: 'UltraFast is always on.',
  },
  'gpt-astra': {
    nameKey: 'Astra Only',
    noteKey: 'Low price; tuned for the Astra models.',
  },
  'gpt-team-pro': {
    nameKey: 'GPT Team Pro',
    noteKey: 'Budget-friendly',
  },
  'gpt-full': {
    nameKey: 'GPT Pro',
    noteKey: 'Pro account pool, full-strength.',
  },
  'gpt-test': {
    nameKey: 'GPT Main',
    noteKey:
      'Anti-degradation tech applied. Low price; every request carries about 20K extra tokens of system prompt.',
  },
  'gpt-2x': {
    nameKey: 'GPT 2x · Jailbreak',
    noteKey:
      'Activation word: 你好; every request carries about 8K extra tokens of system prompt.',
  },
  'claude-kiro': {
    nameKey: 'Claude kiro',
    noteKey:
      'Anti-degradation patched for full-strength output. Billed per credit, not per token; credits are not proportional to tokens. Works with any client.',
  },
  'claude-ccmax': {
    nameKey: 'Claude ccmax',
    noteKey:
      'Only accepts requests sent by Claude Code; other clients get 502.',
  },
  'claude-official': {
    nameKey: 'Claude Official API',
    noteKey:
      'Dedicated enterprise route using only official Anthropic API keys. Model distillation is strictly prohibited.',
  },
  'claude-ccmax-2': {
    nameKey: 'Claude ccmax Channel 2',
    noteKey: 'Backup group',
  },
  'claude-max': {
    nameKey: 'claude-max (light injection)',
    noteKey:
      'First-hand account pool, traceable, freshly signed. Any client. Each request carries a small cached prefix.',
  },
  'claude-max-0inj': {
    nameKey: 'claude-max (no injection)',
    noteKey:
      'First-hand account pool, traceable, freshly signed. Any client. No injected prompt.',
  },
  'claude-fable': {
    nameKey: 'claude-fable (light injection)',
    noteKey:
      'First-hand account pool, traceable, freshly signed. Claude Fable 5 / 5.1 / 5.2 only. Any client.',
  },
  'gemini-ultra': {
    nameKey: 'Gemini Ultra',
    noteKey:
      'Stable line. Gemini 3.6–3.8 Flash / Gemini 4 series, billed per token.',
  },
  'gemini-cache': {
    nameKey: 'Gemini Cache',
    noteKey: 'High cache hit rate; Antigravity reverse proxy.',
  },
  'gemini-tavern': {
    nameKey: 'Gemini Tavern',
    noteKey: 'For role-play; gemini-4-hydrogen / gemini-4-helium.',
  },
  'grok-ultra': {
    nameKey: 'Grok Ultra',
    noteKey: 'Context over 200K is billed at the long-context price.',
  },
  deepseek: {
    nameKey: 'DeepSeek',
    noteKey:
      'Weekdays 9–12 and 14–18 Beijing time cost ×2; off-peak prices are shown. Chat API only.',
  },
  'ds-self': {
    nameKey: 'ds Self-hosted',
    noteKey: 'Self-hosted, uncensored',
  },
  'deepseek-jailbreak': {
    nameKey: 'DeepSeek Jailbreak',
    noteKey:
      'Celebrate 2027. Free during the event until the event quota runs out. Chat and Responses supported.',
  },
  'image-all': {
    nameKey: 'Images · Video',
    noteKey:
      'Images are billed per image in 1K / 2K / 4K tiers; video is billed per second through the async /v1/videos API.',
  },
  'backup-economy': {
    nameKey: 'Backup · Economy',
    noteKey: 'Lower-cost backup line with GPT, Gemini, Grok and image models.',
  },
  'backup-balanced': {
    nameKey: 'Backup · Balanced',
    noteKey: 'Backup line with GPT, Gemini, Grok, DeepSeek and image models.',
  },
}

/** Display order: groups listed above first, then the rest by key. */
export const GROUP_ORDER = Object.keys(GROUP_META)

/** Groups that are never offered to users. */
export const HIDDEN_GROUPS = new Set(['default', 'auto'])

/** Groups billed per upstream credit instead of by token ratio. */
export const CREDIT_GROUPS = new Set(['claude-kiro'])

export function sortGroups(keys: string[]): string[] {
  return [...keys].sort((a, b) => {
    const ia = GROUP_ORDER.indexOf(a)
    const ib = GROUP_ORDER.indexOf(b)
    if (ia !== -1 || ib !== -1) {
      return (ia === -1 ? 999 : ia) - (ib === -1 ? 999 : ib)
    }
    return a.localeCompare(b)
  })
}

type Translate = (key: string) => string

/** Short display name of a group. */
export function groupName(
  key: string,
  t: Translate,
  serverDescription?: string
): string {
  const meta = GROUP_META[key]
  if (meta) return t(meta.nameKey)
  return serverDescription || key
}

/** One-line note of a group, or the server description. */
export function groupNote(
  key: string,
  t: Translate,
  serverDescription?: string
): string {
  const meta = GROUP_META[key]
  if (meta) return t(meta.noteKey)
  return serverDescription ?? ''
}

/** Ratio label such as `×0.5`, or `$0.25 / credit` for credit groups. */
export function ratioLabel(
  key: string,
  ratio: number | undefined,
  /** Per-credit price from /api/pricing; never a hard-coded constant. */
  creditUnitPrice?: number
): string {
  if (CREDIT_GROUPS.has(key)) {
    // No price known: stay silent rather than quote a stale constant.
    return creditUnitPrice == null ? '' : `$${creditUnitPrice} / credit`
  }
  if (ratio == null || !Number.isFinite(ratio)) return ''
  return `×${Number(ratio.toFixed(4))}`
}
