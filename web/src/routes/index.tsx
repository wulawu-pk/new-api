import { createFileRoute, redirect } from '@tanstack/react-router'

import { shouldReloadStaticHome } from '@/lib/static-home'

function StaticHomeFallback() {
  return <p>peroai</p>
}

export const Route = createFileRoute('/')({
  beforeLoad: ({ location, preload }) => {
    if (preload) return
    if (!shouldReloadStaticHome()) return
    const target = new URL(location.href, 'https://static-landing.invalid')
    target.pathname = '/'
    const targetHref = `${target.pathname}${target.search}${target.hash}`
    if (
      window.location.pathname === target.pathname &&
      window.location.search === target.search
    ) {
      if (window.location.hash !== target.hash) {
        window.history.replaceState(window.history.state, '', targetHref)
      }
      window.location.reload()
      return new Promise<void>(() => undefined)
    }
    throw redirect({
      href: targetHref,
      replace: true,
      reloadDocument: true,
    })
  },
  component: StaticHomeFallback,
})
