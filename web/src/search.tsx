import {useLayoutEffect,useRef,useState} from 'react'
import {client,content,holderNames,searchScope,type Chat,type Message,type Status} from './api'
import {Icon} from './art'
import {chatName,useChats} from './chats'
import {Modal} from './dialog'
import {format,symbol,hasFilters,historyPath,type Search,type SearchKind} from './formats'
import {describe,useT} from './language'

export function SearchBox({value,change,close}:{value:Search,change:(next:Search)=>void,close?:()=>void}) {
  const t=useT()
  const [calendar,toggle]=useState(false)
  const input=useRef<HTMLInputElement>(null)
  const labels={files:t('Files','文件'),media:t('Photos & videos','图片与视频'),links:t('Links','链接'),music:t('Music','音乐')}
  const icons={files:'folder',media:'image',links:'link',music:'music'} as const
  const {text,kind,date}=value
  function update(next:Partial<Search>){
    change({...value,...next})
    toggle(false)
    input.current?.focus()
  }
  return <div className="search-box">
    <div className="search">
      <div className="search-field">
        {!kind&&!date&&<Icon name="search" size={16}/>}
        {kind&&<button onClick={()=>update({kind:undefined})} aria-label={t('Remove '+labels[kind]+' filter','移除'+labels[kind]+'筛选')}>{labels[kind]}<Icon name="close" size={13}/></button>}
        {date&&<button onClick={()=>update({date:undefined})} aria-label={t('Remove date filter','移除日期筛选')}>{date}<Icon name="close" size={13}/></button>}
        <input autoFocus ref={input} type="search" autoComplete="off" aria-label={t('Search messages','搜索消息')}
          value={text} onChange={e=>change({...value,text:e.target.value})} placeholder={t('Search messages','搜索消息')}
          onKeyDown={e=>{
            if(e.nativeEvent.isComposing||e.keyCode===229)return
            if(e.key==='Backspace'&&!text&&(date||kind))update(date?{date:undefined}:{kind:undefined})
          }}/>
      </div>
      {close&&<button className="icon" onClick={close} title={t('Close search','关闭搜索')}><Icon name="close"/></button>}
    </div>
    <div className="filter-options">
      {(Object.keys(labels) as SearchKind[]).map(key=><button key={key} aria-pressed={kind===key} onClick={()=>update({kind:kind===key?undefined:key})}>
        <Icon name={icons[key]} size={15}/>{labels[key]}</button>)}
      <button aria-expanded={calendar} aria-pressed={!!date} onClick={()=>toggle(!calendar)}><Icon name="calendar" size={15}/>{t('Date','日期')}</button>
      {calendar&&<input type="date" min="1970-01-01" aria-label={t('Message date','消息日期')} value={date||''} onChange={e=>change({...value,date:e.target.value||undefined})}/>}
    </div>
  </div>
}

type Hit={id:string,time:number,sender:string,excerpt:string,file?:string}
type Page={chat:Chat,hits:Hit[],before?:string}

async function readPage(chat:Chat,query:Search,signal:AbortSignal,before?:string):Promise<Page> {
  const path=historyPath(query,before)
  if(!path)return {chat,hits:[]}
  const scope=client(chat.id)
  const {messages,more}=await scope.get<{messages:Message[],more:boolean}>(path,signal)
  const status=await scope.get<Status>('status',signal)
  if(status.id!==chat.device)throw Error('rejoin_state')
  const names=holderNames(status.devices)
  const needle=query.text.trim().toLowerCase()
  const hits=(messages||[]).map(m=>{
    const text=content(m)
    const start=needle?Math.max(0,text.toLowerCase().indexOf(needle)-40):0
    return {id:m.id,time:m.time_ms,sender:names.get(m.author)||m.author.slice(0,8),
      excerpt:(start?'…':'')+text.slice(start,start+180),file:m.file}
  })
  return {chat,before:more?hits[0]?.id:undefined,hits:hits.reverse()}
}

function Results({entries,query,show}:{entries:Chat[],query:Search,show:(chat:Chat,id:string)=>void}){
  const t=useT()
  const [pages,set]=useState<Page[]>([])
  const [error,fail]=useState<unknown>()
  const [loading,mark]=useState(true)
  const owner=useRef<AbortController>(null)
  const scope=searchScope(entries)
  useLayoutEffect(()=>{
    set([]);fail(undefined);mark(true)
    const todo=entries.filter(c=>c.grouped)
    const controller=owner.current=new AbortController()
    const {signal}=controller
    // Limit parallel reads so the live message and event streams stay responsive.
    async function worker(){
      while(todo.length && !signal.aborted){
        const chat=todo.shift()!
        try{
          const page=await readPage(chat,query,signal)
          if(!signal.aborted && page.hits.length)set(old=>[...old,page].sort((a,b)=>b.hits[0].time-a.hits[0].time))
        }catch(err){if(!signal.aborted)fail(err)}
      }
    }
    const timer=setTimeout(()=>{
      void Promise.all([worker(),worker()]).then(()=>{if(!signal.aborted)mark(false)})
    },180)
    return ()=>{clearTimeout(timer);controller.abort()}
  },[scope,query])
  async function more(page:Page){
    const controller=owner.current
    if(loading || !page.before || !controller)return
    fail(undefined)
    mark(true)
    try{
      const next=await readPage(page.chat,query,controller.signal,page.before)
      if(!controller.signal.aborted)set(old=>old.map(p=>p===page?{...next,hits:[...p.hits,...next.hits]}:p))
    }catch(err){if(!controller.signal.aborted)fail(err)}
    finally{if(!controller.signal.aborted)mark(false)}
  }
  return <>
    {pages.map(page=>{
      const chat=entries.find(c=>c.grouped&&c.id===page.chat.id&&c.device===page.chat.device)
      if(!chat)return null
      return <section key={chat.id}>
      <h3><bdi>{chatName(chat,t,entries)}</bdi></h3>
      {page.hits.map(hit=><button key={hit.id} onClick={()=>show(chat,hit.id)}>
        <Icon name={hit.file?symbol(format(hit.file)):'message'}/>
        <span><bdi>{hit.excerpt}</bdi><small><bdi>{hit.sender}</bdi></small></span>
        <time>{new Date(hit.time).toLocaleDateString(t('en','zh-CN'),{month:'short',day:'numeric'})}</time>
      </button>)}
      {page.before&&<button className="older" disabled={loading} onClick={()=>void more(page)}>{t('Older results','更早的结果')}</button>}
    </section>})}
    {!!error&&<p role="alert">{describe(error,t)}</p>}
    {loading?<p>{t('Searching…','正在搜索…')}</p>:!error&&!pages.length?<p>{t('No matching messages','没有匹配的消息')}</p>:null}
  </>
}

export function SearchAll({close,show}:{close:()=>void,show:(chat:Chat,id:string)=>void}){
  const t=useT()
  const {entries}=useChats()
  const [query,change]=useState<Search>({text:''})
  return <Modal title={t('Search all chats','搜索聊天记录')} close={close}>
    <SearchBox value={query} change={change}/>
    <div className="search-results" aria-live="polite">
      {hasFilters(query)?<Results entries={entries} query={query} show={show}/>:
        <p>{t('Enter a keyword or choose a filter.','输入关键词，或选择筛选条件。')}</p>}
    </div>
  </Modal>
}
