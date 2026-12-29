import type {FileListResponse, FileState, Message, Status} from './api'

export interface FileReport {
  device: string
  signal: AbortSignal
  pending?: boolean
  data?: Omit<FileListResponse, 'files'> & {files: Map<string, FileState>}
  reload: () => void
}

interface View {
  chats?:()=>void
  stalled?: (waiting: boolean) => void
  onResume?: (resume: () => void, signal: AbortSignal) => void
  status: (value?: Status) => void
  history: (id?: string, items?: Message[]) => void
  files: (report?: FileReport) => void
  error: (reason: unknown) => void
}

const stallDelay = 5000

// Subscribe before taking the history snapshot so a concurrent deletion
// cannot be missed. A refresh replaces the whole snapshot after overflow.
export function startFeed(archive: boolean, api: import('./api').Client, view: View) {
  const owner = new AbortController()
  let frame = 0
  let retriedOnResume = false
  function fail(reason: unknown) {
    if (owner.signal.aborted) return
    owner.abort()
    view.stalled?.(false)
    view.error(reason)
  }
  function connect(retryBeforeReady = true) {
    const feeds = new AbortController()
    const signal = AbortSignal.any([feeds.signal, owner.signal])
    let reader: AbortController | undefined
    let snapshot: Status | undefined
    let ready = false
    let rows: Message[] = []
    const deleted = new Set<string>()
    // Only an unfinished snapshot can stall. A live, quiet chat is healthy.
    // Check wall time on resume too, since hidden windows can suspend timers.
    let lastProgress = Date.now()
    let deadline: ReturnType<typeof setTimeout> | undefined
    function checkProgress() {
      if (signal.aborted || ready) return
      const left = stallDelay - (Date.now() - lastProgress)
      if (left > 0) deadline = setTimeout(checkProgress, left)
      else {
        deadline = undefined
        view.stalled?.(true)
      }
    }
    function progress() {
      lastProgress = Date.now()
      if (deadline === undefined) {
        view.stalled?.(false)
        deadline = setTimeout(checkProgress, stallDelay)
      }
    }
    function complete(id: string) {
      ready = true
      retriedOnResume = false
      clearTimeout(deadline)
      deadline = undefined
      view.stalled?.(false)
      // The initial snapshot should not wait for an animation frame.
      view.history(id, rows.slice())
    }
    progress()
    signal.addEventListener('abort', () => clearTimeout(deadline), {once:true})
    view.onResume?.(() => {
      if (ready || signal.aborted) return
      if (retriedOnResume || Date.now() - lastProgress < stallDelay) {
        clearTimeout(deadline)
        checkProgress()
        return
      }
      retriedOnResume = true
      retire()
      connect(false)
    }, signal)
    // File progress can arrive in bursts. Keep at most one read in flight
    // and one trailing refresh, independent of the history subscription.
    let loading = false, dirty = false
    let report: FileReport | undefined
    let timer: ReturnType<typeof setTimeout>
    signal.addEventListener('abort', () => clearTimeout(timer), {once:true})
    function reloadFiles(newAttachment=false) {
      if (signal.aborted || archive || !snapshot?.attachments || !snapshot.grouped || snapshot.removed) return
      if (newAttachment && report && !report.pending) {
        report = {...report,pending:true}
        view.files(report)
      }
      if (loading) { dirty = true; return }
      loading = true
      const device = snapshot.id
      void api.get<FileListResponse>('files', signal).then(data => {
        if (signal.aborted) return
        if (data.device !== device) throw Error('expired')
        const files = new Map((data.files ?? []).map(f=>[f.id,f]))
        report = {device, signal, data:{...data,files}, pending:dirty, reload:()=>reloadFiles()}
        view.files(report)
      }).catch(() => {
        if (signal.aborted) return
        report = {device, signal, pending:dirty, reload:()=>reloadFiles()}
        view.files(report)
      }).finally(() => {
        if (signal.aborted) return
        timer = setTimeout(() => {
          loading = false
          if (dirty) {dirty = false; reloadFiles()}
        }, 200)
      })
    }
    const publish = () => {
      if (ready && !frame) frame = requestAnimationFrame(() => {
        frame = 0
        if (!signal.aborted && snapshot) view.history(snapshot.id, rows.slice())
      })
    }
    async function messages(read: AbortSignal, id: string) {
      const endpoint = archive ? 'archives' : 'messages?follow=true'
      for await (const e of api.stream(endpoint, read)) {
        if (read.aborted) return
        if (e.type === 'done' || e.type === 'ready') {
          // The parallel file snapshot can predate rows in this history.
          if (rows.some(m=>m.file && !report?.data?.files.has(m.id))) reloadFiles(true)
          complete(id)
          if (e.type === 'done') return
        }
        const m = e.message
        if (m && !ready) progress()
        if (!m || deleted.has(m.id)) continue
        // Offline peers can deliver older messages after the live feed starts.
        let lo = ready ? 0 : rows.length, hi = rows.length
        while (lo < hi) {
          const mid = Math.floor((lo + hi) / 2)
          const prev = rows[mid]
          if (prev.time_ms < m.time_ms || (prev.time_ms === m.time_ms && prev.id < m.id)) lo = mid + 1
          else hi = mid
        }
        rows.splice(lo, 0, m)
        if (ready) {
          if (m.file) reloadFiles(true)
          publish()
        }
      }
    }
    function retire() {
      feeds.abort()
      cancelAnimationFrame(frame)
      frame = 0
      view.history()
      view.files()
      view.status(undefined)
    }
    function disconnected(reason: unknown) {
      if (signal.aborted) return
      // Either stream can close first. Stop both, including in-flight
      // status requests, and clear the old identity before asking again.
      retire()
      if (!(reason instanceof api.StreamEnded)) {
        fail(reason)
        return
      }
      // A retired subscription may close before its very first event.
      // With no identity to compare yet, allow just one fresh subscription.
      if (!snapshot) {
        if (retryBeforeReady) connect(false)
        else fail(reason)
        return
      }
      const previous = snapshot
      void api.get<Status>('status', owner.signal).then(next => {
        if (owner.signal.aborted) return
        if (next.id === previous.id && next.grouped === previous.grouped) {
          fail(reason)
          return
        }
        // The new subscription takes its own snapshot after its ready
        // event so deletions between the two connections cannot be lost.
        connect()
      }).catch(fail)
    }
    async function watch() {
      for await (const e of api.stream('events', signal)) {
        if (signal.aborted) return
        if (e.type === 'chats'||e.type==='ready'||e.type==='refresh') view.chats?.()
        if (e.type === 'files') reloadFiles()
        if (!archive && e.type === 'deleted' && e.id) {
          deleted.add(e.id)
          // A deletion can precede both the initial row and a live insert.
          reloadFiles()
          rows = rows.filter(m => m.id !== e.id)
          publish()
        }
        // An incoming invitation can finish while its empty chat is selected.
        const joining = e.type === 'chats' && !snapshot?.grouped
        if (!joining && !['ready', 'refresh', 'devices', 'preferences'].includes(e.type)) continue
        const next = await api.get<Status>('status', signal)
        if (signal.aborted) return
        const bound = e.type === 'ready' ? e.id : snapshot?.id
        if (bound && bound !== next.id) {
          // The old subscription was bound to another identity. Its EOF
          // might still be queued behind this status response.
          retire()
          if (snapshot || retryBeforeReady) connect(false)
          else fail(new api.StreamEnded('service'))
          return
        }
        view.status(next)
        if (snapshot?.id !== next.id || snapshot.grouped !== next.grouped || e.type === 'refresh') {
          reader?.abort()
          cancelAnimationFrame(frame)
          frame = 0
          // Repeated refresh events for the same unfinished history do not
          // count as progress, but the first status starts a new read.
          if (ready || snapshot?.id !== next.id || snapshot.grouped !== next.grouped) progress()
          ready = false
          rows = []
          deleted.clear()
          view.history()
          if (next.grouped || archive) {
            reader = new AbortController()
            const read = AbortSignal.any([signal, reader.signal])
            void messages(read, next.id).catch(err => { if (!read.aborted) disconnected(err) })
          } else complete(next.id)
        }
        snapshot = next
        if (e.type !== 'preferences') reloadFiles()
      }
    }
    void watch().catch(disconnected)
  }
  connect()
  return () => {
    owner.abort()
    cancelAnimationFrame(frame)
  }
}
