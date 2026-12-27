import {useCallback, useContext, useLayoutEffect, useMemo, useRef, useState} from 'react'
import {useVirtualizer} from '@tanstack/react-virtual'
import {useLifetime} from './live'
import {action, content, type Status, type Message} from './api'
import {Language, useT, describe} from './language'
import {Icon, Illustration} from './art'

interface HistoryProps {
  items: Message[]
  status: Status
  archive: boolean
  query: string
  remove: (m: Message) => void
  notify: (text: string) => void
}
function day(ms:number) {
  return new Date(ms).toDateString()
}

export function History({items,status,archive,query,remove,notify}:HistoryProps) {
  const zh = useContext(Language)
  const t = useT()
  const [below,setBelow] = useState(false)
  const [expanded,setExpanded] = useState<string>()
  const list = useRef<HTMLDivElement>(null)
  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase()
    return needle ? items.filter(m => content(m).toLowerCase().includes(needle)) : items
  },[items,query])
  const authors = useMemo(()=>new Map(status.devices.map(d=>[d.id,d])),[status.devices])
  const locale = zh ? 'zh-CN' : 'en'
  const dates = useMemo(()=> new Intl.DateTimeFormat(locale,{dateStyle:'medium'}),[locale])
  const times = useMemo(()=> new Intl.DateTimeFormat(locale,{hour:'2-digit',minute:'2-digit'}),[locale])
  const itemKey = useCallback((i:number) => archive ? i + '-' + filtered[i].id : filtered[i].id, [archive,filtered])
  const bottomThreshold = 90
  const virtual = useVirtualizer({
    count: filtered.length, getScrollElement: () => list.current, estimateSize: () => 98,
    getItemKey: itemKey,
    overscan: 6, anchorTo:'end', followOnAppend:'auto', scrollEndThreshold: bottomThreshold,
  })
  const populated = filtered.length > 0
  const jump = useCallback(() => {
    setBelow(false)
    if (populated) virtual.scrollToEnd()
  }, [populated,virtual])
  useLayoutEffect(jump, [jump,query])
  const height = virtual.getTotalSize()
  useLayoutEffect(() => {
    const el = list.current
    setBelow(!!el && el.scrollHeight-el.clientHeight-el.scrollTop > bottomThreshold)
  }, [height,filtered.length])

  async function copy(text:string) {
    try {
      await navigator.clipboard.writeText(text)
      notify(t('Copied','已复制'))
    } catch { notify(describe(Error('clipboard'),t)) }
  }
  if (!populated) return <div className="center" role="status">
    <Illustration/>
    <h2>{query ? t('No matching messages','没有匹配的消息') : archive ? t('No archived messages','暂无存档消息') : t('Send your first note','发送第一条消息')}</h2>
    <p>{query ? t('Try a different word or phrase.', '换个关键词再试。') : archive ? t('After re-pairing, old history is kept here for viewing on this computer only.', '重新配对后，旧历史仅保留在这台电脑上，可在这里查看。') :
      status.devices.filter(d=>d.current).length > 1 ? t('Your devices will pick it up when they come online.', '设备上线后会自动收到这条消息。') : t('Type a note below or add another device to sync your messages.', '在下方写一条消息，或添加另一台设备来同步消息。')}</p>
  </div>
  return <div className="timeline">
    <div className="scroll" tabIndex={0} ref={list} onScroll={e=>{
      const el = e.currentTarget
      setBelow(el.scrollHeight-el.clientHeight-el.scrollTop > bottomThreshold)
    }} aria-label={t('Message history','消息记录')}>
      <div className="thread" style={{height}}>
        {virtual.getVirtualItems().map(row => {
          const m = filtered[row.index]
          const own = m.author === status.id
          const d = authors.get(m.author)
          const sender = d?.name || t('Device','设备') + ' ' + m.author.slice(0,8)
          const dateStart = row.index===0 || day(m.time_ms)!==day(filtered[row.index-1].time_ms)
          const text = content(m)
          const long = text.length > 4096
          const open = expanded === row.key
          return <article key={row.key} data-index={row.index} ref={virtual.measureElement} className={own?'mine':''} style={{transform:'translateY('+row.start+'px)'}}>
            {dateStart && <div className="day">{day(m.time_ms)===day(Date.now())?t('Today','今天'):dates.format(m.time_ms)}</div>}
            <div className="meta"><bdi>{sender}</bdi>{own && t(' (you)','（本机）')}{(m.author_removed || d?.removed) && t(' · removed',' · 已移除')}<time dateTime={new Date(m.time_ms).toISOString()}>{times.format(m.time_ms)}</time></div>
            <div className="line">
              <div className="bubble">
                <span dir="auto">{long && !open ? text.slice(0,4096)+'…' : text}</span>
                {long && <button className="expand" onClick={()=>setExpanded(open?undefined:String(row.key))}>{open?t('Show less','收起'):t('Read more','展开全文')}</button>}
              </div>
              {!archive && <div className="tools">
                <button className="icon" title={t('Copy text','复制文字')} onClick={()=>void copy(text)}><Icon name="copy" size={16}/></button>
                {!status.removed && <button className="icon danger" title={t('Delete message','删除消息')} onClick={()=>remove(m)}><Icon name="trash" size={16}/></button>}
              </div>}
            </div>
          </article>
        })}
      </div>
    </div>
    {below && <button className="icon bottom" title={t('Latest message','最新消息')} onClick={jump}><Icon name="down"/></button>}
  </div>
}

export function Composer({sent,hidden}: {sent:()=>void,hidden:boolean}) {
  const t = useT()
  const [text,setText] = useState('')
  const [sending,setSending] = useState(false)
  const [error,setError] = useState<unknown>()
  const input = useRef<HTMLTextAreaElement>(null)
  const life = useLifetime()
  useLayoutEffect(()=>{
    const el = input.current
    if (!el) return
    el.style.height = '0'
    el.style.height = Math.min(el.scrollHeight,160)+'px'
  },[text,hidden])
  // Keep the draft in this identity's component, with no editable controls
  // mounted while a read-only archive or connection error is visible.
  if (hidden) return null
  async function send() {
    const signal = life.current
    if (!signal || signal.aborted || !text.trim() || sending) return
    if (new TextEncoder().encode(text).length > 1048576) {setError(Error('text')); return}
    setSending(true)
    setError(null)
    try {
      await action('messages',signal,{text})
      if (signal.aborted) return
      setText(current=>current===text?'':current)
      input.current?.focus()
      sent()
    } catch (err) {if (!signal.aborted) setError(err)}
    finally {if (!signal.aborted) setSending(false)}
  }
  return <div className="composer-area">
    {!!error && <p role="alert" className="warning">{describe(error,t)}</p>}
    <form className="composer" onSubmit={e=>{e.preventDefault();void send()}}>
      <textarea ref={input} value={text} rows={1} onChange={e=>{setText(e.target.value);setError(null)}}
        placeholder={t('Write a message…','输入消息…')} aria-label={t('Message','消息')}
        onKeyDown={e=>{
          if (e.key==='Enter' && !e.shiftKey && !e.nativeEvent.isComposing && e.keyCode!==229) {
            e.preventDefault()
            void send()
          }
        }}/>
      <button className="send" title={t('Send message','发送消息')} disabled={!text.trim() || sending}><Icon name="send" size={20}/></button>
    </form>
    <div className="keyhint">{t('Enter to send · Shift + Enter for a new line','Enter 发送 · Shift + Enter 换行')}</div>
  </div>
}
