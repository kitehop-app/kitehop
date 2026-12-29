import {useId,useLayoutEffect,useRef,useState} from 'react'
import {Icon} from './art'
import {firstDay,lastDay,monthGrid,moveDay,moveMonth} from './calendar'
import {localDate} from './formats'
import {useT} from './language'
import './calendar.css'

export function DateFilter({value,select}:{value?:string,select:(day?:string)=>void}) {
  const t=useT()
  const trigger=useRef<HTMLButtonElement>(null)
  const popup=useRef<HTMLElement>(null)
  const id=useId()
  const [cursor,focus]=useState('')
  const [months,showMonths]=useState(false)
  const open=!!cursor
  const today=localDate(Date.now())
  const lang=t('en','zh-CN')
  const week=t('Mo Tu We Th Fr Sa Su','一 二 三 四 五 六 日').split(' ')
  const year=cursor.slice(0,4)
  const month=Number(cursor.slice(5,7))
  const monthName=new Intl.DateTimeFormat(lang,{month:'short',timeZone:'UTC'})
  const fullDate=new Intl.DateTimeFormat(lang,{dateStyle:'long',timeZone:'UTC'})
  const title=new Intl.DateTimeFormat(lang,{year:'numeric',month:'long',timeZone:'UTC'})

  function dismiss(){
    focus('')
    trigger.current?.focus({preventScroll:true})
  }
  function choose(day?:string){
    focus('')
    select(day)
  }

  useLayoutEffect(()=>{
    const el=popup.current,button=trigger.current
    if(!el||!button)return
    const place=()=>{
      const anchor=button.getBoundingClientRect()
      const left=Math.min(anchor.left,innerWidth-el.offsetWidth-10)
      const below=anchor.bottom+7,above=anchor.top-7-el.offsetHeight
      const top=below+el.offsetHeight<=innerHeight-10?below:above>=10?above:innerHeight-el.offsetHeight-10
      el.style.left=Math.max(10,left)+'px'
      el.style.top=Math.max(10,top)+'px'
    }
    function escape(e:KeyboardEvent){
      if(e.key==='Escape'&&!e.isComposing){
        e.preventDefault()
        e.stopPropagation()
        dismiss()
      }
    }
    const outside=(e:Event)=>{
      if(e.target instanceof Node && !el.contains(e.target)&&!button.contains(e.target))focus('')
    }
    place()
    const size=new ResizeObserver(place)
    size.observe(el)
    window.addEventListener('resize',place)
    document.addEventListener('keydown',escape,true)
    document.addEventListener('scroll',place,true)
    document.addEventListener('pointerdown',outside,true)
    document.addEventListener('focusin',outside,true)
    return ()=>{
      size.disconnect()
      window.removeEventListener('resize',place)
      document.removeEventListener('keydown',escape,true)
      document.removeEventListener('scroll',place,true)
      document.removeEventListener('pointerdown',outside,true)
      document.removeEventListener('focusin',outside,true)
    }
  },[open])
  useLayoutEffect(()=>{
    if(!cursor)return
    const active=document.activeElement
    if(active?.matches('.calendar-title button:not(:first-child):enabled')&&popup.current?.contains(active))return
    popup.current?.querySelector<HTMLButtonElement>('[data-cursor]')?.focus({preventScroll:true})
  },[cursor,months])

  const heading=months?year:title.format(Date.parse(cursor||today))
  return <>
    <button ref={trigger} aria-haspopup="dialog" aria-controls={open?id:undefined}
      aria-expanded={open} aria-pressed={!!value} onClick={()=>{
        showMonths(false)
        focus(open?'':value||localDate(Date.now()))
      }}><Icon name="calendar" size={15}/>{t('Date','日期')}</button>
    {open&&<section id={id} role="dialog" ref={popup} aria-label={t('Message date','消息日期')}
      className="calendar">
      <div className="calendar-title">
        <button type="button" onClick={()=>showMonths(!months)} aria-expanded={months}>
          <span aria-live="polite">{heading}</span><Icon name="caret" size={15}/>
        </button>
        <button aria-label={months?t('Previous year','上一年'):t('Previous month','上个月')}
          disabled={months?year==='1970':cursor.slice(0,7)===firstDay.slice(0,7)}
          onClick={()=>focus(moveMonth(cursor,months?-12:-1))}><Icon name="previous" size={17}/></button>
        <button aria-label={months?t('Next year','下一年'):t('Next month','下个月')}
          disabled={months?year==='9999':cursor.slice(0,7)===lastDay.slice(0,7)}
          onClick={()=>focus(moveMonth(cursor,months?12:1))}><Icon name="next" size={17}/></button>
      </div>
      {months?<div className="calendar-months">
        {Array.from({length:12},(_,i)=><button key={i} data-cursor={month===i+1?'':undefined}
          aria-pressed={month===i+1} onClick={()=>{focus(moveMonth(cursor,i+1-month));showMonths(false)}}>
          {monthName.format(Date.UTC(2000,i,1))}
        </button>)}
      </div>:<div className="calendar-grid" onKeyDown={e=>{
        if(e.altKey||e.ctrlKey||e.metaKey)return
        const next=moveDay(cursor,e.key,e.shiftKey)
        if(next){e.preventDefault();focus(next)}
      }}>
        {week.map(w=><span key={w} aria-hidden="true">{w}</span>)}
        {monthGrid(cursor).map((day,i)=>day?<button key={day}
          aria-label={fullDate.format(Date.parse(day))} aria-pressed={value===day}
          aria-current={day===today?'date':undefined}
          className={day.slice(5,7)===cursor.slice(5,7)?'':'adjacent'}
          tabIndex={cursor===day?0:-1} data-cursor={cursor===day?'':undefined}
          onClick={()=>choose(day)}>{Number(day.slice(8))}</button>:<span key={i}/>)}
      </div>}
      <div className="calendar-actions">
        <button disabled={!value} onClick={()=>choose()}>{t('Clear','清除')}</button>
        <button onClick={()=>choose(localDate(Date.now()))}>{t('Today','今天')}</button>
      </div>
    </section>}
  </>
}
