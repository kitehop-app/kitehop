import {createContext, useContext, useEffect, useRef, useState} from 'react'
import * as api from './api'
import {startFeed, type FileReport} from './feed'

export const ClientContext = createContext<api.Client>(api.client(''))
export const useAPI = ()=>useContext(ClientContext)

export function useLifetime() {
  const current = useRef<AbortSignal | null>(null)
  useEffect(() => {
    const owner = new AbortController()
    current.current = owner.signal
    return () => owner.abort()
  }, [])
  return current
}

export function useLive(archive: boolean, revision: number, chats:()=>void) {
  const client=useAPI()
  const [status, setStatus] = useState<api.Status>()
  const [files, setFiles] = useState<FileReport>()
  const [history, setHistory] = useState<{id:string, archive:boolean, revision:number, items:api.Message[]}>()
  const [error, setError] = useState<unknown>(null)
  const [waiting, setWaiting] = useState<{client:api.Client,archive:boolean,revision:number}>()
  useEffect(() => {
    setHistory(undefined)
    setFiles(undefined)
    setError(null)
    return startFeed(archive, client, {
      chats,
      stalled: value => setWaiting(value ? {client,archive,revision} : undefined),
      onResume(resume,signal) {
        const wake = () => { if (!document.hidden) resume() }
        window.addEventListener('focus',wake,{signal})
        document.addEventListener('visibilitychange',wake,{signal})
      },
      status: setStatus,
      files: setFiles,
      error:reason=>{
        setError(reason)
        // An empty slot can disappear before its own stream observes
        // the catalog change. Consult the surviving directory as well.
        if(reason instanceof api.StreamEnded || (reason instanceof Error && reason.message==='not_found'))chats()
      },
      history(id, items) {
        setHistory(id && items ? {id, archive, revision, items} : undefined)
      },
    })
  }, [archive, revision,client,chats])
  // Never show archive rows with active-history actions, even for a single
  // render between a view change and the previous effect's cleanup.
  const items = history && history.id === status?.id && history.archive === archive &&
    history.revision === revision ? history.items : undefined
  const stalled = waiting?.client === client && waiting.archive === archive && waiting.revision === revision
  return {status, items, error, stalled, files:items && !archive && status?.attachments && !status.removed && files?.device === status.id ? files : undefined}
}
