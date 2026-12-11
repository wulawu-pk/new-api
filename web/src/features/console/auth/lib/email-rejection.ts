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
import i18next from 'i18next'

import { getServerErrorSources } from '@/lib/server-error-message'

export const DISPOSABLE_EMAIL_MESSAGE =
  'Temporary email addresses are not supported. Please use a regular email address.'
const RESTRICTED_EMAIL_MESSAGE =
  "This email address is not allowed by the administrator's email policy."

const REJECTION_CODES: Record<string, string> = {
  EMAIL_DISPOSABLE_REJECTED: DISPOSABLE_EMAIL_MESSAGE,
  EMAIL_ADDRESS_REJECTED: RESTRICTED_EMAIL_MESSAGE,
}
const REJECTION_MESSAGES = new Set([
  DISPOSABLE_EMAIL_MESSAGE,
  RESTRICTED_EMAIL_MESSAGE,
])

/**
 * When the server refused the email address itself (temporary mailbox or the
 * administrator's domain policy), returns the translated reason so the form
 * can show it on the email field; otherwise null.
 */
export function emailRejectionMessage(value: unknown): string | null {
  for (const source of getServerErrorSources(value)) {
    if (typeof source.code === 'string' && REJECTION_CODES[source.code]) {
      return i18next.t(REJECTION_CODES[source.code])
    }
    for (const text of [source.message_key, source.message]) {
      if (typeof text === 'string' && REJECTION_MESSAGES.has(text)) {
        return i18next.t(text)
      }
    }
  }
  return null
}
