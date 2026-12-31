import {useState,type ReactNode} from 'react'
import {canPair,holderNames,type Device,type Status} from './api'
import {Icon} from './art'
import {ChatIcon,chatName,useChats} from './chats'
import {useT,describe} from './language'
import {DeviceLabel,deviceList} from './manage'
import './devices.css'

export function directory(status?:Status,selected?:string){
  const devices=status?deviceList(status):[]
  return {devices,device:devices.find(d=>d.id===selected)??devices[0],names:holderNames(devices)}
}

type Book = ReturnType<typeof directory>
export function DeviceSidebar({book,status,choose,pair,drawer,error,retry,restores}:{
  drawer:boolean,error:unknown,retry:()=>void,restores:ReactNode,
  book:Book,status?:Status,choose:(id:string)=>void,pair:()=>void
}){
  const t=useT()
  const [text,search]=useState('')
  const query=text.trim().toLowerCase()
  const available=book.devices.filter(d=>[book.names.get(d.id),d.name,d.original_name].some(n=>n?.toLowerCase().includes(query)))
  return <section className="sidebar device-sidebar" aria-label={t('Devices','设备')}>
    <div className="sidebar-head">
      <h2>{t('Devices','设备')}</h2>
      {canPair(status)&&<button className="icon" title={t('Add a device','添加设备')} aria-haspopup="dialog" onClick={pair}><Icon name="plus" size={21}/></button>}
    </div>
    <label className="find-all">
      <Icon name="search" size={16}/>
      <input type="search" aria-label={t('Search devices','搜索设备')} placeholder={t('Search devices','搜索设备')}
        autoComplete="off" value={text} onChange={e=>search(e.target.value)} onKeyDown={e=>{
          if(text&&e.key==='Escape'&&!e.nativeEvent.isComposing){
            e.preventDefault();e.stopPropagation();search('')
          }
        }}/>
    </label>
    {drawer&&(error?<div className="center" role="alert">
      <p>{describe(error,t)}</p><button className="button" onClick={retry}>{t('Retry','重试')}</button>
    </div>:!status&&<p className="center" role="status">{t('Loading…','加载中…')}</p>)}
    <div className="chat-list device-entries">
      {restores}
      {available.map(d=>{
        const name=book.names.get(d.id)||d.name
        const state=d.removed?t('Removed','已移除'):d.id===status?.id?t('This computer','这台电脑'):d.online?t('Online','在线'):t('Offline','离线')
        return <button key={d.id} title={name} aria-label={name+' · '+state} aria-current={d.id===book.device?.id?'page':undefined} onClick={()=>choose(d.id)}>
          <DeviceLabel device={d} name={name} self={d.id===status?.id}/>
        </button>
      })}
      {status&&!available.length&&<p>{t('No matching devices','没有匹配的设备')}</p>}
    </div>
  </section>
}

export function DeviceDetails({book,status,error,showList,back,open,rename,forget,retry}:{
  book:Book,status?:Status,error:unknown,showList:()=>void,back:()=>void,open:(id:string)=>void,
  rename:(id:string)=>void,forget:(device:Device)=>void,retry:()=>void
}){
  const t=useT()
  const {entries}=useChats()
  const d=book.device
  const self=d?.id===status?.id
  const rooms=d&&!d.removed?entries.filter(c=>c.grouped&&!c.incoming&&!c.dissolved&&(c.primary||self||c.members?.includes(d.id))):[]
  return <section className="device-page" aria-label={t('Device details','设备详情')}>
    <header className="top">
      <button className="icon mobile" title={t('Devices','设备')} onClick={showList}><Icon name="panel"/></button>
      <button className="icon device-back" title={t('Back','返回')} onClick={back}><Icon name="previous"/></button>
      <h1>{t('Device details','设备详情')}</h1>
    </header>
    {error?<div role="alert" className="center"><p>{describe(error,t)}</p><button className="button" onClick={retry}>{t('Retry','重试')}</button></div>
      :!status||!d?<div className="center" role="status">{t('Loading…','加载中…')}</div>:
      <div className="device-scroll" key={d.id}>
        <div className="device-content">
          <div className="device-identity">
            <DeviceLabel device={d} name={book.names.get(d.id)||d.name} self={self}/>
            {d.original_name&&d.original_name!==d.name&&<small><bdi>{d.original_name}</bdi></small>}
          </div>
          {!status.removed&&entries.length>0&&<button className="button secondary" onClick={()=>rename(d.id)}>
            <Icon name="edit" size={15}/>{t('Rename device','重命名设备')}
          </button>}
          {rooms.length>0&&<div className="device-rooms">
            <h2>{t('Device groups','设备组')} <span>{rooms.length}</span></h2>
            {rooms.map(c=><button key={c.id} onClick={()=>open(c.id)}>
              <ChatIcon icon={c.icon} primary={c.primary}/><bdi>{chatName(c,t,entries)}</bdi><Icon name="next" size={16}/>
            </button>)}
          </div>}
          {!self&&!status.removed&&<button className="remove-device" onClick={()=>forget(d)}>
            <Icon name="trash" size={16}/>{t('Remove device','移除设备')}
          </button>}
        </div>
      </div>}
  </section>
}
