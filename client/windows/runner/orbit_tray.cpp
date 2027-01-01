#include "orbit_tray.h"
#include "resource.h"
#include <flutter/method_result_functions.h>
#include <flutter/standard_method_codec.h>
#include <algorithm>
#include <map>

namespace {
using Value = flutter::EncodableValue;
using Map = flutter::EncodableMap;
using List = flutter::EncodableList;
constexpr UINT kOrbitTrayEvent = WM_APP + 101;
const Value* Find(const Map& map, const char* key) {
  const auto it = map.find(Value(key));
  return it == map.end() ? nullptr : &it->second;
}
std::string Text(const Map& map, const char* key) {
  const auto* value = Find(map,key);
  const auto* s = value ? std::get_if<std::string>(value) : nullptr;
  return s ? *s : "";
}
bool Flag(const Map& map,const char* key) {
  const auto* value = Find(map,key);
  const auto* b = value ? std::get_if<bool>(value) : nullptr;
  return b && *b;
}
std::wstring Wide(const std::string& s) {
  if (s.empty()) return L"";
  const auto length = static_cast<int>(s.size());
  const int count = MultiByteToWideChar(CP_UTF8, 0, s.data(), length, nullptr, 0);
  std::wstring out(static_cast<size_t>(count), L'\0');
  if (count) MultiByteToWideChar(CP_UTF8, 0, s.data(), length, out.data(), count);
  return out;
}
std::wstring Label(const std::string& s) {
  std::wstring out;
  for (auto c : Wide(s)) {if (c==L'&') out+=L'&'; if(c>=32) out+=c;if(out.size()>52){out+=L'…';break;}}
  return out;
}
void Popup(HMENU p, HMENU sub, const wchar_t* label) {
  if (!sub) return;
  if (!AppendMenuW(p, MF_POPUP, reinterpret_cast<UINT_PTR>(sub), label)) DestroyMenu(sub);
}
}  // namespace

OrbitTray::OrbitTray(HWND window, flutter::BinaryMessenger* messenger)
    : window_(window), taskbar_created_(RegisterWindowMessageW(L"TaskbarCreated")),
      channel_(std::make_unique<flutter::MethodChannel<Value>>(messenger,"orbit/tray",&flutter::StandardMethodCodec::GetInstance())) {
  AddIcon();
  channel_->SetMethodCallHandler([this](const auto& call, auto response) {
    const auto* map = call.arguments() ? std::get_if<Map>(call.arguments()) : nullptr;
    if (call.method_name() != "state" || !map) {response->NotImplemented();return;}
    const bool was_connected = Flag(state_, "connected");
    for (const auto& entry : *map) state_.insert_or_assign(entry.first,entry.second);
    if (!registered_ ||
        (was_connected != Flag(state_, "connected") && !SetIcon(NIM_MODIFY))) {
      // Explorer may have restarted before the TaskbarCreated message arrives.
      AddIcon();
    }
    response->Success();
  });
}
OrbitTray::~OrbitTray() {
  NOTIFYICONDATAW icon{};icon.cbSize=sizeof(icon);icon.hWnd=window_;icon.uID=1;
  Shell_NotifyIconW(NIM_DELETE,&icon);
  channel_->SetMethodCallHandler(nullptr);
}
bool OrbitTray::SetIcon(DWORD operation) {
  const bool connected = Flag(state_, "connected");
  const auto instance = GetModuleHandleW(nullptr);
  const auto resource = MAKEINTRESOURCEW(connected ? IDI_TRAY_ONLINE : IDI_TRAY_OFFLINE);
  NOTIFYICONDATAW icon{};
  icon.cbSize = sizeof(icon);
  icon.hWnd = window_;
  icon.uID = 1;
  icon.uFlags = NIF_ICON | NIF_TIP;
  icon.hIcon = reinterpret_cast<HICON>(LoadImageW(instance, resource, IMAGE_ICON,
      GetSystemMetrics(SM_CXSMICON), GetSystemMetrics(SM_CYSMICON), LR_SHARED));
  if (!icon.hIcon) icon.hIcon = LoadIconW(instance, MAKEINTRESOURCEW(IDI_APP_ICON));
  wcscpy_s(icon.szTip, connected ? L"Orbit VPN — подключено" : L"Orbit VPN — отключено");
  if (operation == NIM_ADD) {
    icon.uFlags |= NIF_MESSAGE;
    icon.uCallbackMessage = kOrbitTrayEvent;
  }
  return Shell_NotifyIconW(operation, &icon) != FALSE;
}
void OrbitTray::AddIcon() {
  registered_ = SetIcon(NIM_ADD) || SetIcon(NIM_MODIFY);
}
void OrbitTray::Show() {
  ShowWindow(window_, IsIconic(window_)?SW_RESTORE:SW_SHOW);SetForegroundWindow(window_);
}
bool OrbitTray::Handle(UINT message, WPARAM, LPARAM lparam) {
  if (taskbar_created_ && message==taskbar_created_) {AddIcon();return true;}
  if (message==WM_CLOSE && registered_ && !closing_) {ShowWindow(window_,SW_HIDE);return true;}
  if (message!=kOrbitTrayEvent) return false;
  if (lparam==WM_LBUTTONDBLCLK) Show();
  if (lparam==WM_RBUTTONUP || lparam==WM_CONTEXTMENU) Menu();
  return true;
}
void OrbitTray::Menu() {
  if (closing_) return;
  HMENU menu=CreatePopupMenu();if(!menu)return;
  std::map<UINT,std::pair<std::string,Value>> commands;
  UINT next=100;
  auto item=[&](HMENU root,const wchar_t* label,const char* method,Value arg=Value(),UINT flags=0u){
    AppendMenuW(root,MF_STRING|flags,next,label);commands.emplace(next++,std::make_pair(std::string(method),std::move(arg)));
  };
  auto chosen=L"Сервер: "+Label(Text(state_,"name"));
  AppendMenuW(menu,MF_STRING|MF_GRAYED,0,chosen.c_str());AppendMenuW(menu,MF_SEPARATOR,0,nullptr);
  item(menu,Flag(state_,"connected")?L"Отключиться":L"Подключиться","toggle");
  HMENU servers=CreatePopupMenu();
  const auto* groupsValue=Find(state_,"groups");
  const auto* groups=groupsValue ? std::get_if<List>(groupsValue) : nullptr;
  if (servers) item(servers,L"Авто · лучший сервер","auto",Value(),Flag(state_,"autoSelect")?MF_CHECKED:0u);
  if (servers && groups) {
    for (const auto& value:*groups) {
      const auto* group=std::get_if<Map>(&value);if(!group)continue;
      const auto* v=Find(*group,"servers");const auto* list=v?std::get_if<List>(v):nullptr;if(!list||list->empty())continue;
      HMENU section=CreatePopupMenu();if(!section)continue;
      for(size_t begin=0;begin<list->size();begin+=24) {
        const size_t end=std::min(begin+24,list->size());
        HMENU page=list->size()>24?CreatePopupMenu():section;if(!page)continue;
        for(size_t i=begin;i<end;++i) {const auto* profile=std::get_if<Map>(&(*list)[i]);if(!profile)continue;
          item(page,Label(Text(*profile,"name")).c_str(),"select",Value(Text(*profile,"id")),!Flag(state_,"autoSelect") && Text(*profile,"id")==Text(state_,"selected")?MF_CHECKED:0u);
        }
        if(page!=section) Popup(section,page,(std::to_wstring(begin+1)+L"–"+std::to_wstring(end)).c_str());
      }
      Popup(servers,section,Label(Text(*group,"name")).c_str());
    }
  }
  if(servers && GetMenuItemCount(servers)>0)Popup(menu,servers,L"Сменить сервер");else if(servers)DestroyMenu(servers);
  HMENU modes=CreatePopupMenu();if(modes){
    const auto mode=Text(state_,"mode");
    const std::pair<const char*,const wchar_t*> choices[]={{"auto",L"Авто"},{"proxy",L"Proxy"},{"tun",L"TUN · Xray"},{"openvpn",L"OpenVPN"}};
    for(const auto& c:choices)item(modes,c.second,"mode",Value(c.first),mode==c.first?MF_CHECKED:0u);
    Popup(menu,modes,L"Режим транспорта");
  }
  item(menu,L"Маршрутизация для группы","routing",Value(),Flag(state_,"routing")?MF_CHECKED:0u);
  item(menu,L"Импорт из буфера обмена","import");AppendMenuW(menu,MF_SEPARATOR,0,nullptr);
  item(menu,L"Показать окно","show");item(menu,L"Выйти","exit");
  POINT cursor{};GetCursorPos(&cursor);SetForegroundWindow(window_);
  const UINT id=static_cast<UINT>(TrackPopupMenu(menu,TPM_RETURNCMD|TPM_RIGHTBUTTON|TPM_NONOTIFY,cursor.x,cursor.y,0,window_,nullptr));
  PostMessageW(window_,WM_NULL,0,0);DestroyMenu(menu);
  const auto command=commands.find(id);if(command==commands.end())return;
  const auto& action=command->second.first;
  if(action=="show" || action=="import")Show();
  if(action=="show")return;
  auto arg=std::make_unique<Value>(command->second.second);
  if(action=="exit") {
    closing_=true;const HWND window=window_;
    auto done=std::make_unique<flutter::MethodResultFunctions<Value>>(
      [window](const Value*){PostMessageW(window,WM_CLOSE,0,0);},
      [window](const std::string&,const std::string&,const Value*){PostMessageW(window,WM_CLOSE,0,0);},
      [window](){PostMessageW(window,WM_CLOSE,0,0);});
    channel_->InvokeMethod(action,std::move(arg),std::move(done));
  } else channel_->InvokeMethod(action,std::move(arg));
}
