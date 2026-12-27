import {useEffect, useRef, useState} from 'react'
import * as api from './api'
import {startFeed, type FileReport} from './feed'

export function useLifetime() {
  const current = useRef<AbortSignal | null>(null)
  useEffect(() => {
    const owner = new AbortController()
    current.current = owner.signal
    return () => owner.abort()
  }, [])
  return current
}

export function useLive(archive: boolean, revision: number) {
  const [status, setStatus] = useState<api.Status>()
  const [files, setFiles] = useState<FileReport>()
  const [history, setHistory] = useState<{id:string, archive:boolean, revision:number, items:api.Message[]}>()
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    setHistory(undefined)
    setFiles(undefined)
    setError(null)
    return startFeed(archive, api, {
      status: setStatus,
      files: setFiles,
      error: setError,
      history(id, items) {
        setHistory(id && items ? {id, archive, revision, items} : undefined)
      },
    })
  }, [archive, revision])
  // Never show archive rows with active-history actions, even for a single
  // render between a view change and the previous effect's cleanup.
  const items = history && history.id === status?.id && history.archive === archive &&
    history.revision === revision ? history.items : undefined
  return {status, items, error, files:items && !archive && status?.attachments && !status.removed && files?.device === status.id ? files : undefined}
}
