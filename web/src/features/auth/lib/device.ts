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
/*
 * Device signals for the signup-gift guard (privacy policy §1.3). Sent only
 * with the registration request; the backend never stores them on the
 * account, it hands them to the database rule that grants at most one signup
 * gift per device.
 *
 * - device_id: a random id kept in localStorage and a first-party cookie, so
 *   clearing one of them does not reset it.
 * - device_fp: SHA-256 of stable browser traits (screen, timezone, languages,
 *   hardware hints, WebGL renderer, a canvas render). It survives clearing
 *   site data and switching accounts in the same browser.
 */

export const DEVICE_ID_KEY = 'peroai_did'
const ID_HEX = /^[0-9a-f]{32}$/
const COOKIE_MAX_AGE = 60 * 60 * 24 * 400 // browsers cap cookies at 400 days

function randomHex(bytes: number): string {
  const buf = new Uint8Array(bytes)
  globalThis.crypto.getRandomValues(buf)
  return Array.from(buf, (b) => b.toString(16).padStart(2, '0')).join('')
}

function readCookie(name: string): string {
  const prefix = `${name}=`
  for (const part of document.cookie.split(';')) {
    const item = part.trim()
    if (item.startsWith(prefix)) {
      return decodeURIComponent(item.slice(prefix.length))
    }
  }
  return ''
}

/** Returns this browser's device id, creating and persisting one if needed. */
export function getDeviceId(): string {
  let stored = ''
  try {
    stored = window.localStorage.getItem(DEVICE_ID_KEY) ?? ''
  } catch {
    // storage blocked: fall back to the cookie
  }
  if (!ID_HEX.test(stored)) stored = readCookie(DEVICE_ID_KEY)
  const id = ID_HEX.test(stored) ? stored : randomHex(16)
  try {
    window.localStorage.setItem(DEVICE_ID_KEY, id)
  } catch {
    // ignore
  }
  const secure = location.protocol === 'https:' ? '; secure' : ''
  document.cookie = `${DEVICE_ID_KEY}=${id}; max-age=${COOKIE_MAX_AGE}; path=/; samesite=lax${secure}`
  return id
}

function webglRenderer(): string {
  try {
    const canvas = document.createElement('canvas')
    const gl = (canvas.getContext('webgl') ??
      canvas.getContext('experimental-webgl')) as WebGLRenderingContext | null
    if (!gl) return ''
    const ext = gl.getExtension('WEBGL_debug_renderer_info')
    const vendor = ext
      ? gl.getParameter(ext.UNMASKED_VENDOR_WEBGL)
      : gl.getParameter(gl.VENDOR)
    const renderer = ext
      ? gl.getParameter(ext.UNMASKED_RENDERER_WEBGL)
      : gl.getParameter(gl.RENDERER)
    return `${vendor}~${renderer}`
  } catch {
    return ''
  }
}

function canvasSample(): string {
  try {
    const canvas = document.createElement('canvas')
    canvas.width = 220
    canvas.height = 40
    const ctx = canvas.getContext('2d')
    if (!ctx) return ''
    ctx.textBaseline = 'top'
    ctx.font = "14px 'Arial'"
    ctx.fillStyle = '#f60'
    ctx.fillRect(100, 1, 62, 20)
    ctx.fillStyle = '#069'
    ctx.fillText('peroai \u{1F510} 设备', 2, 15)
    ctx.fillStyle = 'rgba(102, 204, 0, 0.7)'
    ctx.fillText('peroai \u{1F510} 设备', 4, 17)
    return canvas.toDataURL()
  } catch {
    return ''
  }
}

/** The raw trait string that is hashed into device_fp (exported for tests). */
export function deviceFingerprintSource(): string {
  const nav = navigator as Navigator & { deviceMemory?: number }
  let timezone = ''
  try {
    timezone = Intl.DateTimeFormat().resolvedOptions().timeZone ?? ''
  } catch {
    // ignore
  }
  return [
    nav.userAgent,
    nav.platform,
    (nav.languages ?? [nav.language]).join(','),
    timezone,
    new Date().getTimezoneOffset(),
    `${screen.width}x${screen.height}x${screen.colorDepth}`,
    window.devicePixelRatio,
    nav.hardwareConcurrency ?? '',
    nav.deviceMemory ?? '',
    nav.maxTouchPoints ?? '',
    webglRenderer(),
    canvasSample(),
  ].join('|')
}

async function sha256Hex(text: string): Promise<string> {
  const digest = await globalThis.crypto.subtle.digest(
    'SHA-256',
    new TextEncoder().encode(text)
  )
  return Array.from(new Uint8Array(digest), (b) =>
    b.toString(16).padStart(2, '0')
  ).join('')
}

/** Device id and fingerprint hash to send with a registration. Never throws. */
export async function collectDeviceSignals(): Promise<{
  device_id: string
  device_fp: string
}> {
  let deviceId = ''
  let fingerprint = ''
  try {
    deviceId = getDeviceId()
  } catch {
    // ignore
  }
  try {
    fingerprint = await sha256Hex(deviceFingerprintSource())
  } catch {
    // ignore
  }
  return { device_id: deviceId, device_fp: fingerprint }
}
