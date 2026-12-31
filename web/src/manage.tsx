import {useState} from 'react'
import {action,canEndChat,canInvite,canPair,client,holderNames,isChat,remove,type ChatAction,type Device,type Status} from './api'
import {Icon} from './art'
import {ChatIcon,chatName,endLabel,iconLabels,useChats} from './chats'
import {Modal} from './dialog'
import {describe,useT} from './language'
import {useLifetime} from './live'

export type Panel={kind:'menu'|'new'|'choose'|'join'|'rename'|'discard'|'members'} | {kind:'devices',edit?:string} | {kind:'invite',chat:string}
interface Props {
  panel:Panel
  status:Status
  primary:Status
  show:(next?:Panel)=>void
  pair:(after?:string)=>void
  forget:(device:Device,primary:boolean)=>void
  saved:(notice:string)=>void
}

export function DeviceLabel({device:d,name,self,rooms}:{device:Device,name:string,self?:boolean,rooms?:string}){
  const t=useT()
  const glyph=self?'laptop':/iphone|android|pixel|手机|ipad/i.test(d.name)?'phone':/macbook|laptop/i.test(d.name)?'laptop':'desktop'
  return <>
    <span className="avatar"><Icon name={glyph} size={19}/><i className={(self||d.online)&&!d.removed?'online':''}/></span>
    <span className="name"><bdi title={name+' · '+d.id.slice(0,12)}>{name}</bdi>
      <small title={rooms}>{d.removed?t('Removed','已移除'):self?t('This computer','这台电脑'):d.online?t('Online','在线'):t('Offline','离线')}{rooms&&' · '+rooms}</small>
    </span>
  </>
}

export function deviceList(status:Status) {
  const self=status.devices.find(d=>d.id===status.id)||
    {id:status.id,name:status.name,current:true,online:true,removed:status.removed}
  return [self,...status.devices.filter(d=>d.id!==status.id&&d.current&&!d.removed)]
}

export function Manage({panel,status,primary,show,pair,forget,saved}:Props){
  const {current,entries,refresh,switchTo,confirmEnd,moving}=useChats()
  const t=useT()
  const {kind}=panel
  const editing=kind==='rename'
  const target=panel.kind==='invite'?entries.find(c=>c.id===panel.chat):current
  const base=entries.find(c=>c.primary)
  const everyone=deviceList(primary)
  const initial=panel.kind==='devices'?panel.edit:undefined
  const [name,setName]=useState(editing?current?.name||'':everyone.find(d=>d.id===initial)?.name||'')
  const [icon,setIcon]=useState(editing?current?.icon||'chat':'home')
  const [alias,rename]=useState(initial)
  const [chosen,choose]=useState<string[]>([])
  const [confirm,check]=useState(false)
  const [busy,wait]=useState(false)
  const [error,fail]=useState<unknown>()
  const life=useLifetime()
  const close=()=>{if(!busy)show()}
  const names=holderNames(everyone)
  const custom=entries.filter(canInvite)
  const all=kind==='devices'||!current||current.primary
  const source=all?primary:status
  const members=deviceList(source)
  const memberNames=holderNames(members)
  const editingDevice=everyone.find(d=>d.id===alias)
  const display=target?chatName(target,t,entries):t('All devices','所有设备')
  const titles={menu:t('Device groups','设备组'),choose:t('Choose a device group','选择设备组'),new:t('New device group','创建设备组'),
    join:t('Join a device group','加入设备组'),rename:t('Rename device group','重命名设备组'),discard:t('Discard empty device group','移除空设备组'),
    devices:t('Devices','设备'),members:display,invite:t('Invite to “'+display+'”','邀请到“'+display+'”')}
  const invite=t('Invite devices','邀请设备')
  const add=t('Add a device','添加设备')
  const cancel=t('Cancel','取消')
  const save=t('Save','保存')
  const localName=t('Rename device','重命名设备')
  const original=editingDevice?.original_name||editingDevice?.name
  const normalized=(v:string)=>v.trim().normalize('NFKC').toLowerCase()
  const invalid=!name.trim() || new TextEncoder().encode(name.trim()).length>128 || /[\p{Cc}\p{Cf}]/u.test(name)
  const duplicate=alias&&everyone.some(d=>d.id!==alias&&normalized(d.name)===normalized(name))
  const problem=duplicate?t('Another device uses this name.','已有同名设备，请换一个名称。'):
    invalid||Array.from(name.trim()).length>24?t('Use 1–24 characters without control characters.','请输入 1 至 24 个字符，避免控制字符。'):''
  const slots=kind==='invite'?[...target?.members||[],...target?.pending_devices||[]]:[]
  const available=everyone.slice(1).filter(d=>!slots.includes(d.id))
  const selected=available.filter(d=>chosen.includes(d.id))
  const stale=chosen.length!==selected.length || kind==='invite'&&(!target||!canInvite(target))
  const local=!all&&current?.dissolved
  function endButton(action:ChatAction){
    if(!current||current.device!==status.id||!canEndChat(current,action))return null
    const choice={chat:current,action}
    return <button className="button danger" disabled={moving} onClick={()=>{show();confirmEnd(choice)}}>
      <Icon name={action==='leave'?'trash':'close'} size={16}/>{endLabel(choice,t)}
    </button>
  }
  const leave=!all&&endButton('leave')
  const icons=iconLabels(t)
  async function submit(reset=false){
    const signal=life.current
    if(!signal||signal.aborted||busy||!base||base.device!==primary.id)return
    wait(true)
    fail(undefined)
    try{
      if(alias){
        if(!editingDevice||(!reset&&problem))return
        await client(base.id).action('alias',signal,{device:alias,name:reset?'':name.trim()})
        if(!signal.aborted)saved(reset?t('Original name restored','已恢复原名'):t('Device name saved','设备名已保存'))
      }else if(kind==='discard'&&current&&!current.primary&&!current.grouped&&!current.pending&&!current.incoming){
        await remove('chats/'+current.id,signal)
        if(!signal.aborted)switchTo('')
      }else{
        if(stale||(kind==='invite'?!target||!chosen.length:invalid))return
        const result=kind==='invite'&&target?await client(target.id).action('invite',signal,{devices:chosen}):
          editing&&current?await client(current.id).action('name',signal,{name:name.trim(),icon}):
          await action('chats',signal,kind==='join'?{name:name.trim(),join:true}:{name:name.trim(),icon,devices:chosen})
        if(!isChat(result))throw Error('service')
        // An invitation or rename response must never resurrect a chat
        // that another window has already removed or made read-only.
        if(!signal.aborted)switchTo(result.id,kind==='new'||kind==='join'?result:undefined)
      }
      if(!signal.aborted){refresh();show()}
    }catch(err){if(!signal.aborted)fail(err)}
    finally{if(!signal.aborted)wait(false)}
  }
  const selectors=<>
    <h3>{t('Paired devices','已配对的设备')}{chosen.length?' · '+chosen.length:''}</h3>
    <div className="device-list">
      {available.map(d=><button key={d.id} className="picker-row" type="button" aria-pressed={chosen.includes(d.id)}
        onClick={()=>choose(old=>old.includes(d.id)?old.filter(id=>id!==d.id):[...old,d.id])}>
        <DeviceLabel device={d} name={names.get(d.id)||d.name}/>
        <span className="tick">{chosen.includes(d.id)&&<Icon name="check" size={15}/>}</span>
      </button>)}
      {!available.length&&<p>{kind==='new'?t('You can add devices later.','以后可以再邀请设备。'):
        t('No other paired devices available.','暂无其他可邀请的已配对设备。')}</p>}
      {kind==='invite'&&target&&canInvite(target)&&canPair(primary)&&<button className="pair-first" type="button" onClick={()=>pair(target.id)}>
        <Icon name="plus"/>{t('Pair a new device first','先配对新设备')}</button>}
    </div>
    {selected.some(d=>!d.online)&&<p>{t('Offline devices will be invited when they reconnect.','离线设备将在重新连接后收到邀请。')}</p>}
    {stale&&<p role="alert">{t('The device list changed. Reopen this window to continue.','设备列表已变化，请重新打开此窗口。')}</p>}
  </>
  return <Modal title={alias?localName:confirm?t('Confirm invitation','确认邀请'):titles[kind]} close={close}>
    <div className="manage">
      {alias?<form onSubmit={e=>{e.preventDefault();void submit()}}>
        {!editingDevice?<p role="alert">{describe(Error('membership'),t)}</p>:<>
          <p>{t('Original name','原名')} · <bdi>{original}</bdi></p>
          <label>{t('Name on this computer','本机显示名称')}<input autoFocus autoComplete="off" value={name} onChange={e=>setName(e.target.value)}/></label>
          {problem?<p role="alert">{problem}</p>:<p>{t('Only visible here. The name on other devices stays the same.','仅在这台电脑显示，其他设备上的名称不变。')}</p>}
          <footer>{editingDevice.original_name&&editingDevice.name!==editingDevice.original_name&&<button type="button" className="quiet" disabled={busy} onClick={()=>void submit(true)}>{t('Restore original','恢复原名')}</button>}
            <button type="button" className="button" disabled={busy} onClick={()=>{if(initial)close();else{rename(undefined);fail(undefined)}}}>{cancel}</button>
            <button className="button primary" disabled={busy||!!problem||name.trim()===editingDevice.name}>{save}</button></footer>
        </>}
      </form>:kind==='menu'?<div className="chat-actions">
        <button onClick={()=>show({kind:'new'})}><Icon name="message"/>{titles.new}</button>
        <button onClick={()=>show({kind:'choose'})}><Icon name="devices"/>{invite}</button>
        {canPair(primary)&&<button onClick={()=>pair()}><Icon name="plus"/>{add}</button>}
        <button onClick={()=>show({kind:'join'})}><Icon name="link"/>{titles.join}</button>
      </div>:kind==='choose'?<div className="chat-actions">
        {custom.map(c=><button key={c.id} onClick={()=>show({kind:'invite',chat:c.id})}>
          <ChatIcon icon={c.icon}/><bdi>{chatName(c,t,entries)}</bdi><Icon name="next"/></button>)}
        {!custom.length&&<p>{t('Create a device group to invite specific devices.','创建设备组后，就可以单独邀请设备。')}</p>}
        <button onClick={()=>show({kind:'new'})}><Icon name="plus"/>{titles.new}</button>
      </div>:kind==='members'||kind==='devices'?<>
        {all&&<p>{t('All paired devices receive new messages and files in All devices.','所有已配对的设备都会收到“所有设备”里的新消息和文件。')}</p>}
        {local?<p>{t('This device group has been dissolved. You can still search local history and save files that are on this computer.',
          '设备组已解散。你仍可搜索本机历史，另存已下载的文件。')}</p>:<>
        <div className="device-list">{members.map((d,i)=>{
          const local=all?d.id:i===0?primary.id:d.primary_id
          const peer=everyone.find(other=>other.id===local)
          const rooms=all?entries.filter(c=>c.grouped&&!c.dissolved&&(c.primary||!i||c.members?.includes(d.id)))
            .map(c=>chatName(c,t,entries)).join(t(', ','、')):undefined
          return <div className="picker-row" key={d.id}>
            <DeviceLabel device={d} name={memberNames.get(d.id)||d.name} self={i===0} rooms={rooms}/>
            {peer&&base&&<button className="icon" title={localName+' · '+d.name} onClick={()=>{rename(peer.id);setName(peer.name)}}><Icon name="edit" size={16}/></button>}
            {i!==0&&!source.removed&&<button className="icon danger" title={t('Remove ','移除 ')+d.name} onClick={()=>forget(d,all)}><Icon name="close" size={17}/></button>}
          </div>
        })}</div>
        {!all&&target?.pending_devices?.map(id=><p key={id}><bdi>{names.get(id)||id.slice(0,8)}</bdi> · {t('Invitation pending','等待加入')}</p>)}
        <footer>
          {!all&&<button className="quiet" onClick={()=>show({kind:'rename'})}><Icon name="edit" size={16}/>{titles.rename}</button>}
          {!all&&current&&!current.grouped&&!current.pending&&!current.incoming&&<button className="button danger" onClick={()=>show({kind:'discard'})}>{titles.discard}</button>}
          {all?canPair(primary)&&<button className="button primary" onClick={()=>pair()}><Icon name="plus"/>{add}</button>:
            current&&current.device===source.id&&canInvite(current)&&source.grouped&&!source.removed&&<button className="button primary" onClick={()=>show({kind:'invite',chat:current.id})}><Icon name="plus"/>{invite}</button>}
        </footer>
        </>}
        {leave&&<div className="chat-end">
          {leave}{endButton('dissolve')}
        </div>}
      </>:<form onSubmit={e=>{
        e.preventDefault()
        if(kind==='invite'&&!confirm){check(true);return}
        void submit()
      }}>
        {kind==='discard'?<blockquote><bdi>{display}</bdi></blockquote>:kind==='invite'?
          (confirm?<><p>{t('These devices will have access to the existing messages, photos and files in “'+display+'”.','以下设备将可以查看“'+display+'”已有的消息、照片和文件。')}</p>
            <blockquote>{selected.map(d=><div key={d.id}><bdi>{names.get(d.id)}</bdi></div>)}</blockquote>
            {stale&&<p role="alert">{describe(Error('membership'),t)}</p>}</>:selectors):<>
          <label>{t('Device group name','设备组名称')}<input autoFocus required autoComplete="off" value={name}
            placeholder={t('Home, Work…','家里、工作…')} onChange={e=>setName(e.target.value)}/></label>
          {name&&invalid&&<p role="alert">{describe(Error('name'),t)}</p>}
          {kind==='join'?<p>{t('Pair with one of your devices in this group. Other device groups stay separate.','请与该组中你自己的另一台设备配对，其他设备组不受影响。')}</p>:<>
            <h3>{t('Device group icon','设备组图标')}</h3>
            <div className="icon-options">
              {Object.entries(icons).map(([key,title])=><button type="button" key={key} title={title} aria-pressed={icon===key} onClick={()=>setIcon(key)}><ChatIcon icon={key}/></button>)}
            </div>
            {kind==='new'&&<>{selectors}<p>{t('Only devices you invite can access the messages and files in this group.','只有你邀请的设备能查看这里的消息和文件。')}</p></>}
          </>}
        </>}
        <footer><button type="button" className="button" disabled={busy} onClick={()=>confirm?check(false):close()}>{confirm?t('Back','返回'):cancel}</button>
          <button type="submit" className={'button '+(kind==='discard'?'destructive':'primary')}
            disabled={busy||stale||(kind==='invite'?!chosen.length:kind!=='discard'&&invalid)}>
            {kind==='invite'?confirm?t('Invite','邀请'):t('Continue','继续'):editing?save:kind==='new'?chosen.length?t('Create and invite','创建并邀请'):t('Create','创建'):kind==='join'?t('Continue','继续'):titles.discard}
          </button>
        </footer>
      </form>}
      {!!error&&<p role="alert">{describe(error,t)}</p>}
    </div>
  </Modal>
}
