#pragma once
#include <windows.h>
#include <shellapi.h>
#include <flutter/encodable_value.h>
#include <flutter/method_channel.h>
#include <memory>
#include <string>

class OrbitTray {
 public:
  OrbitTray(HWND window, flutter::BinaryMessenger* messenger);
  ~OrbitTray();
  bool Handle(UINT message, WPARAM wparam, LPARAM lparam);
 private:
  void Show();
  void Menu();
  bool SetIcon(DWORD operation);
  void AddIcon();
  HWND window_;
  UINT taskbar_created_;
  bool registered_ = false;
  bool closing_ = false;
  flutter::EncodableMap state_;
  std::unique_ptr<flutter::MethodChannel<flutter::EncodableValue>> channel_;
};
