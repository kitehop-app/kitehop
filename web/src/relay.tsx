import {useId,useSyncExternalStore} from 'react'
import {action,get} from './api'
import {localSwitch} from './clipboard'
import {useT} from './language'
import './relay.css'

const relay=localSwitch({get,action},'clipboard')

interface SettingSwitchProps {
  label:string
  name?:string
  hint:string
  enabled:boolean
  busy:boolean
  change:(enabled:boolean)=>void
}

export function SettingSwitch({label,name,hint,enabled,busy,change}:SettingSwitchProps) {
  const t=useT()
  return <button className="settings-switch" type="button" role="switch" aria-checked={enabled}
    aria-disabled={busy} aria-label={name??label} aria-describedby={hint}
    onClick={()=>{if(!busy)change(!enabled)}}>
    <span>{label}</span>
    <small>{busy?t('Saving…','正在保存…'):enabled?t('On','已开启'):t('Off','已关闭')}</small>
    <span className="switch-track" aria-hidden="true"/>
  </button>
}

export function Relay() {
  const t=useT()
  const hint=useId()
  const {setting,saving,error}=useSyncExternalStore(relay.subscribe,relay.read)
  const shortcut=document.documentElement.classList.contains('mac')||navigator.platform.startsWith('Mac')?'⌘V':'Ctrl+V'
  if(setting?.available===false)return <p>{t('Open the KiteHop desktop app to use clipboard relay.','请在 KiteHop 桌面版中使用剪贴板接力。')}</p>
  return <div className="relay">
    {setting ? <SettingSwitch label={t('Use on this computer','在这台电脑上使用')}
      name={t('Clipboard relay on this computer','这台电脑的剪贴板接力')} hint={hint}
      enabled={setting.enabled} busy={!!saving} change={relay.change}/> : !error&&<p role="status">{t('Loading…','加载中…')}</p>}
    {error&&<p role="alert">{error==='load'?t('Can’t check clipboard relay. Retrying…','无法获取接力状态，正在重试…'):
      t('Couldn’t confirm the change. Check the switch and try again.','未能确认更改。请检查开关状态后重试。')}</p>}
    {setting?.enabled&&setting.problem&&<p role="alert">{t('Clipboard relay is having trouble. Check clipboard access and the KiteHop service.','接力暂时遇到问题，请检查剪贴板权限和 KiteHop 后台服务。')}</p>}
    <div id={hint}>
      <p>{t('Copy text or an image on another device, then press ','在另一台设备上复制文字或图片，在这里按 ')}<kbd>{shortcut}</kbd>
        {t(' here. Each copy replaces your clipboard. KiteHop keeps no clipboard history.',
          ' 就能粘贴。新复制的内容会覆盖上一条，KiteHop 不保存剪贴板历史。')}</p>
      <p className="relay-privacy">{t('All connected devices with relay on immediately share new copies, including passwords and codes, regardless of the current device group.',
        '所有已连接且开启接力的设备都会立即同步新复制的内容，包括密码和验证码，不受当前设备组限制。')}</p>
    </div>
  </div>
}
