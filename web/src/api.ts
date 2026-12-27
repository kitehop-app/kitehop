export interface Device {
  id: string
  name: string
  online: boolean
  current: boolean
  removed: boolean
}
export interface Preferences {
  language: 'system' | 'zh' | 'en'
  preview: 'private' | 'source' | 'full'
}
export interface Status {
  id: string
  name: string
  devices: Device[]
  grouped: boolean
  removed: boolean
  fallback: boolean
  pending: boolean
  rejoin_pending: boolean
  rejoin_token?: string
  preferences?: Preferences
}
export interface Message {
  id: string
  time_ms: number
  author: string
  author_removed: boolean
  text?: string
  file?: string
}
export function content(message: Message) {
  return message.text || message.file || ''
}
export interface Packet {
  type: string
  id?: string
  message?: Message
  prompt?: string
  code?: string
  name?: string
  error?: string
}
type Input = Record<string, string>

const sessionKey = 'kitehop.window'
let key = ''

export async function login(signal: AbortSignal) {
  const token = new URLSearchParams(location.hash.slice(1)).get('token')
  if (location.hash) history.replaceState(null, '', location.pathname)
  if (!token) {
    key = sessionStorage.getItem(sessionKey) || ''
    if (!key) throw Error('session')
    return
  }
  const response = await fetch('/session', {
    signal, method: 'POST', credentials: 'same-origin', redirect: 'error',
    headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ token }),
  })
  if (!response.ok) throw Error('session')
  const data = await response.json()
  if (signal.aborted || typeof data.key !== 'string' || !data.key) throw Error('session')
  // Cookies are shared across ports. Keep the second credential scoped
  // to this tab and origin, including when the user refreshes the page.
  key = data.key
  sessionStorage.setItem(sessionKey, key)
}

async function request(path: string, signal: AbortSignal, input?: Input, remove = false) {
  const response = await fetch('/api/' + path, {
    signal, cache: 'no-store', redirect: 'error', credentials: 'same-origin',
    method: remove ? 'DELETE' : input ? 'POST' : 'GET',
    headers: { 'X-KiteHop': key, 'Content-Type': 'application/json' },
    body: input && JSON.stringify(input),
  })
  if (!response.ok) {
    if (response.status === 403) throw Error('session')
    throw Error((await response.json()).error || 'service')
  }
  return response
}

export async function get<T>(path: string, signal: AbortSignal): Promise<T> {
  return (await request(path, signal)).json()
}

export async function action(path: string, signal: AbortSignal, input: Input) {
  const response = await request(path, signal, input)
  return response.json() as Promise<{id?:string}>
}

// Keep changes from different windows independent. Only the status feed
// updates the controls, so a late POST reply cannot undo a newer choice.
export async function setPreference<K extends keyof Preferences>(field: K, value: Preferences[K], signal: AbortSignal) {
  const response = await request('preferences', signal, {[field]:value})
  const result: Preferences = await response.json()
  if (result?.[field] !== value) throw Error('service')
}

export async function remove(path: string, signal: AbortSignal) {
  const response = await request(path, signal, undefined, true)
  await response.json()
}

// A complete EOF on a live stream may mean an identity was retired.
// A truncated event or a missing pairing result is still an error.
export class StreamEnded extends Error {}

// A chunk can contain partial UTF-8 characters and several complete events.
// Cancel the reader even when a consumer stops at the first terminal event.
export async function* stream(path: string, signal: AbortSignal, input?: Input) {
  const response = await request(path, signal, input)
  if (!response.body) throw Error('service')
  const reader = response.body.pipeThrough(new TextDecoderStream()).getReader()
  let rest = ''
  try {
    for (;;) {
      const {done, value} = await reader.read()
      if (done) throw rest ? Error('service') : new StreamEnded('service')
      const lines = (rest + value).split('\n')
      rest = lines.pop()!
      for (const line of lines) {
        if (!line || signal.aborted) continue
        const event: Packet = JSON.parse(line)
        if (path === 'archives' && event.type === 'error' && event.error === 'expired') {
          throw new StreamEnded('expired')
        }
        if (event.type === 'error') throw Error(event.error || 'service')
        yield event
      }
    }
  } finally {
    await reader.cancel().catch(() => {})
  }
}
