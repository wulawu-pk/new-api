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
import { ArrowUpRight, Check, Copy, MessagesSquare, X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Popover,
  PopoverContent,
  PopoverTrigger,
  PopoverTitle,
  PopoverDescription,
} from '@/components/ui/popover'
import { copyToClipboard } from '@/lib/copy-to-clipboard'

const groupId = '1097417175'
const invitation = 'https://qm.qq.com/q/jl9HawWieA'

export function QQGroupPopover() {
  const { i18n } = useTranslation()
  const zh = /^zh/i.test(i18n?.resolvedLanguage || i18n?.language || '')
  const label = zh ? 'QQ 交流群' : 'QQ Group'
  const [open, setOpen] = useState(false)
  const [copied, setCopied] = useState<boolean | null>(null)
  useEffect(() => {
    if (copied === null) return
    const timer = window.setTimeout(() => setCopied(null), 1800)
    return () => window.clearTimeout(timer)
  }, [copied])
  let text = zh ? '复制群号' : 'Copy ID'
  if (copied === true) text = zh ? '已复制' : 'Copied'
  if (copied === false) text = zh ? '请手动复制' : 'Select ID'
  const CopyIcon = copied ? Check : Copy
  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next)
        setCopied(null)
      }}
    >
      <PopoverTrigger
        aria-label={label}
        title={label}
        className='text-t-fg2 hover:bg-t-ink/6 hover:text-t-accent data-popup-open:text-t-accent focus-visible:outline-t-accent flex size-9 shrink-0 items-center justify-center rounded-full transition-colors focus-visible:outline-2'
      >
        <MessagesSquare
          className='size-[1.15rem]'
          strokeWidth={1.7}
          aria-hidden
        />
      </PopoverTrigger>
      <PopoverContent
        align='end'
        sideOffset={9}
        collisionPadding={12}
        className='text-t-fg bg-t-bg2 ring-t-ink/10 w-[min(340px,calc(100vw-28px))] gap-0 rounded-[14px] p-[18px] shadow-xl motion-reduce:animate-none'
      >
        <div className='flex items-center gap-2'>
          <MessagesSquare aria-hidden className='text-t-accent size-4' />
          <PopoverTitle className='text-[15px] font-semibold'>
            peroai {label}
          </PopoverTitle>
          <button
            type='button'
            aria-label={zh ? '关闭' : 'Close'}
            onClick={() => setOpen(false)}
            className='text-t-dim hover:text-t-fg hover:bg-t-ink/5 -my-1.5 -mr-2 ml-auto grid size-9 place-items-center rounded-full'
          >
            <X aria-hidden className='size-4' />
          </button>
        </div>
        <PopoverDescription className='text-t-fg2 mt-1 mb-3 text-[13px]'>
          {zh
            ? '在 QQ 中打开，或复制群号搜索。'
            : 'Open in QQ or search by group ID.'}
        </PopoverDescription>
        <div className='bg-t-bg3 border-t-ink/10 mb-3.5 flex items-center justify-between gap-2 rounded-[9px] border py-1.5 pr-2 pl-3'>
          <code className='text-t-accent font-mono text-[17px] tracking-wide select-all'>
            {groupId}
          </code>
          <button
            type='button'
            aria-live='polite'
            onClick={async () => setCopied(await copyToClipboard(groupId))}
            className='hover:border-(--t-accent) hover:text-t-accent border-t-ink/10 inline-flex min-h-9 items-center gap-1.5 rounded-[7px] border px-2 text-[13px] whitespace-nowrap transition-colors'
          >
            <CopyIcon aria-hidden className='size-3.5' />
            {text}
          </button>
        </div>
        <a
          href={invitation}
          target='_blank'
          rel='noopener noreferrer'
          className='bg-t-accent text-t-bg inline-flex h-11 items-center justify-center gap-1.5 rounded-lg text-[13px] font-semibold hover:brightness-105 active:brightness-95'
        >
          {zh ? '一键加群' : 'Join the group'}
          <ArrowUpRight className='size-4' aria-hidden />
        </a>
      </PopoverContent>
    </Popover>
  )
}
