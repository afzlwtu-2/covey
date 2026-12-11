#include "my_application.h"

#include <flutter_linux/flutter_linux.h>

#include <cstdlib>
#include <cstring>

#include "desktop_texture.h"
#include "flutter/generated_plugin_registrant.h"

struct _MyApplication {
  GtkApplication parent_instance;
  char** dart_entrypoint_arguments;
  GtkWindow* window;
  FlMethodChannel* shell_channel;
  // A page requested before Dart asked for it with "ready".
  gchar* pending_page;
  gboolean dart_ready;
  // The window has an alpha channel: Flutter's translucent background shows the desktop.
  gboolean translucent;
};

G_DEFINE_TYPE(MyApplication, my_application, GTK_TYPE_APPLICATION)

// On Wayland, Flutter's GTK view can deadlock on the first resize: the main
// thread waits for a frame at the new size while Mesa's EGL waits for the
// compositor (seen on COSMIC with Mesa 26.3 and Flutter 3.50, with Impeller
// and Skia alike). XWayland does not have this problem, so GTK tries X11
// first and falls back to the session's choice. A single backend in
// GDK_BACKEND (for example "wayland") or COVEY_WAYLAND=1 is respected.
// Only GTK's own startup sees the change (see startup below).
static gchar* session_gdk_backend = nullptr;
static gboolean backend_preferred = FALSE;

static void prefer_x11_backend() {
  const gchar* current = g_getenv("GDK_BACKEND");
  if (g_strcmp0(g_getenv("COVEY_WAYLAND"), "1") == 0 ||
      g_getenv("DISPLAY") == nullptr ||
      (current != nullptr && strchr(current, ',') == nullptr &&
       g_strcmp0(current, "*") != 0)) {
    return;
  }
  session_gdk_backend = g_strdup(current);
  g_autofree gchar* order = g_strconcat(
      "x11,", current == nullptr ? "*" : current, nullptr);
  g_setenv("GDK_BACKEND", order, TRUE);
  backend_preferred = TRUE;
}

// GTK has opened its display; programs Covey starts get the session value.
static void restore_session_backend() {
  if (!backend_preferred) return;
  if (session_gdk_backend == nullptr) {
    g_unsetenv("GDK_BACKEND");
  } else {
    g_setenv("GDK_BACKEND", session_gdk_backend, TRUE);
  }
  g_clear_pointer(&session_gdk_backend, g_free);
  backend_preferred = FALSE;
}

// Whether the window has a title bar. Settings → Window writes "on" or "off"
// to <data dir>/covey/window-decorations; with no file, tiling window managers
// (which draw their own borders) get no title bar and everything else does.
static gboolean window_decorated() {
  g_autofree gchar* path = g_build_filename(g_get_user_data_dir(), "covey",
                                            "window-decorations", nullptr);
  g_autofree gchar* text = nullptr;
  if (g_file_get_contents(path, &text, nullptr, nullptr) && text != nullptr) {
    g_strstrip(text);
    if (g_strcmp0(text, "off") == 0) return FALSE;
    if (g_strcmp0(text, "on") == 0) return TRUE;
  }
  const gchar* names[] = {g_getenv("XDG_CURRENT_DESKTOP"),
                          g_getenv("XDG_SESSION_DESKTOP"),
                          g_getenv("DESKTOP_SESSION")};
  const gchar* tiling[] = {"sway", "i3",     "hyprland", "niri",
                           "river", "bspwm", "awesome",  "qtile",
                           "herbstluftwm", "xmonad", "dwm", nullptr};
  for (const gchar* name : names) {
    if (name == nullptr) continue;
    g_autofree gchar* lower = g_ascii_strdown(name, -1);
    for (int i = 0; tiling[i] != nullptr; i++) {
      if (strstr(lower, tiling[i]) != nullptr) return FALSE;
    }
  }
  return TRUE;
}

// Whether the window should see through: Settings → Appearance → Window
// opacity writes a value below 1 to <data dir>/covey/window-opacity. GTK picks
// a window's visual before it is shown, so turning it on takes a restart;
// Flutter changes the opacity itself live.
static gboolean window_opacity_wanted() {
  g_autofree gchar* path = g_build_filename(g_get_user_data_dir(), "covey",
                                            "window-opacity", nullptr);
  g_autofree gchar* text = nullptr;
  if (!g_file_get_contents(path, &text, nullptr, nullptr) || text == nullptr) {
    return FALSE;
  }
  g_strstrip(text);
  gdouble value = g_ascii_strtod(text, nullptr);
  return value > 0 && value < 0.995;
}

// Pages come from the tray ("open-page" action) or --page=; Dart shows
// them (see LinuxShell in lib/core/linux_shell.dart).
static void open_page(MyApplication* self, const gchar* page) {
  if (page == nullptr || *page == '\0') return;
  if (self->shell_channel == nullptr || !self->dart_ready) {
    g_free(self->pending_page);
    self->pending_page = g_strdup(page);
    return;
  }
  g_autoptr(FlValue) args = fl_value_new_string(page);
  fl_method_channel_invoke_method(self->shell_channel, "openPage", args,
                                  nullptr, nullptr, nullptr);
}

static void shell_call_cb(FlMethodChannel* channel, FlMethodCall* call,
                          gpointer user_data) {
  MyApplication* self = MY_APPLICATION(user_data);
  const gchar* method = fl_method_call_get_name(call);
  g_autoptr(FlMethodResponse) response = nullptr;
  if (g_strcmp0(method, "ready") == 0) {
    self->dart_ready = TRUE;
    FlValue* page = self->pending_page == nullptr
                        ? fl_value_new_null()
                        : fl_value_new_string(self->pending_page);
    g_clear_pointer(&self->pending_page, g_free);
    response = FL_METHOD_RESPONSE(fl_method_success_response_new(page));
    fl_value_unref(page);
  } else if (g_strcmp0(method, "present") == 0) {
    if (self->window != nullptr) gtk_window_present(self->window);
    response = FL_METHOD_RESPONSE(fl_method_success_response_new(nullptr));
  } else if (g_strcmp0(method, "setDecorated") == 0) {
    FlValue* args = fl_method_call_get_args(call);
    if (self->window != nullptr && args != nullptr &&
        fl_value_get_type(args) == FL_VALUE_TYPE_BOOL) {
      gtk_window_set_decorated(self->window, fl_value_get_bool(args));
    }
    response = FL_METHOD_RESPONSE(fl_method_success_response_new(nullptr));
  } else if (g_strcmp0(method, "translucent") == 0) {
    g_autoptr(FlValue) value = fl_value_new_bool(self->translucent);
    response = FL_METHOD_RESPONSE(fl_method_success_response_new(value));
  } else if (g_strcmp0(method, "decorated") == 0) {
    g_autoptr(FlValue) value = fl_value_new_bool(
        self->window == nullptr ? TRUE : gtk_window_get_decorated(self->window));
    response = FL_METHOD_RESPONSE(fl_method_success_response_new(value));
  } else {
    response = FL_METHOD_RESPONSE(fl_method_not_implemented_response_new());
  }
  fl_method_call_respond(call, response, nullptr);
}

static void open_page_action_cb(GSimpleAction* action, GVariant* parameter,
                                gpointer user_data) {
  MyApplication* self = MY_APPLICATION(user_data);
  if (self->window == nullptr) {
    g_application_activate(G_APPLICATION(self));
  } else {
    gtk_window_present(self->window);
  }
  open_page(self, g_variant_get_string(parameter, nullptr));
}

static gchar* page_argument(gchar** arguments) {
  for (gchar** arg = arguments; arg != nullptr && *arg != nullptr; arg++) {
    if (g_str_has_prefix(*arg, "--page=")) {
      return g_strdup(*arg + strlen("--page="));
    }
  }
  return nullptr;
}

// Called when first Flutter frame received.
static void first_frame_cb(MyApplication* self, FlView* view) {
  gtk_widget_show(gtk_widget_get_toplevel(GTK_WIDGET(view)));
}

// Implements GApplication::activate.
static void my_application_activate(GApplication* application) {
  MyApplication* self = MY_APPLICATION(application);
  // One window: launching Covey again (or the tray's Open Covey) raises it.
  if (self->window != nullptr) {
    gtk_window_present(self->window);
    return;
  }

  GtkWindow* window =
      GTK_WINDOW(gtk_application_window_new(GTK_APPLICATION(application)));
  self->window = window;
  g_object_add_weak_pointer(G_OBJECT(window),
                            reinterpret_cast<gpointer*>(&self->window));
  gtk_window_set_default_size(window, 1280, 720);

  // If you want to use a header bar, uncomment the following lines.
  // Header bars are commonly used in GNOME based desktop environments and
  // allow additional widgets to be added to the title bar.
  // See https://docs.gtk.org/gtk3/class.HeaderBar.html
  // GtkHeaderBar* header_bar = GTK_HEADER_BAR(gtk_header_bar_new());
  // gtk_widget_show(GTK_WIDGET(header_bar));
  // gtk_header_bar_set_show_close_button(header_bar, TRUE);
  // gtk_window_set_titlebar(window, GTK_WIDGET(header_bar));

  gtk_window_set_title(window, "Covey");
  gtk_window_set_decorated(window, window_decorated());

  g_autoptr(FlDartProject) project = fl_dart_project_new();
  fl_dart_project_set_dart_entrypoint_arguments(
      project, self->dart_entrypoint_arguments);

  // A translucent window needs an RGBA visual and a compositor (any Wayland
  // compositor, or a compositing X11 window manager).
  self->translucent = FALSE;
  if (window_opacity_wanted()) {
    GdkScreen* screen = gtk_widget_get_screen(GTK_WIDGET(window));
    GdkVisual* visual = gdk_screen_get_rgba_visual(screen);
    if (visual != nullptr && gdk_screen_is_composited(screen)) {
      gtk_widget_set_visual(GTK_WIDGET(window), visual);
      gtk_widget_set_app_paintable(GTK_WIDGET(window), TRUE);
      self->translucent = TRUE;
    }
  }

  FlView* view = fl_view_new(project);
  GdkRGBA background_color;
  // Black until Flutter paints; clear when the window shows the desktop.
  gdk_rgba_parse(&background_color,
                 self->translucent ? "#00000000" : "#000000");
  fl_view_set_background_color(view, &background_color);
  gtk_widget_show(GTK_WIDGET(view));
  gtk_container_add(GTK_CONTAINER(window), GTK_WIDGET(view));

  // Show the window when Flutter renders.
  // Requires the view to be realized so we can start rendering.
  g_signal_connect_swapped(view, "first-frame", G_CALLBACK(first_frame_cb),
                           self);
  gtk_widget_realize(GTK_WIDGET(view));

  fl_register_plugins(FL_PLUGIN_REGISTRY(view));
  desktop_texture_register(fl_plugin_registry_get_registrar_for_plugin(
      FL_PLUGIN_REGISTRY(view), "CoveyDesktopTexture"));
  g_autoptr(FlStandardMethodCodec) codec = fl_standard_method_codec_new();
  self->shell_channel = fl_method_channel_new(
      fl_engine_get_binary_messenger(fl_view_get_engine(view)),
      "dev.covey/linux_shell", FL_METHOD_CODEC(codec));
  fl_method_channel_set_method_call_handler(self->shell_channel, shell_call_cb,
                                            self, nullptr);

  gtk_widget_grab_focus(GTK_WIDGET(view));
}

// Implements GApplication::local_command_line.
static gboolean my_application_local_command_line(GApplication* application,
                                                  gchar*** arguments,
                                                  int* exit_status) {
  MyApplication* self = MY_APPLICATION(application);
  // Strip out the first argument as it is the binary name.
  self->dart_entrypoint_arguments = g_strdupv(*arguments + 1);

  g_autofree gchar* page = page_argument(*arguments);

  g_autoptr(GError) error = nullptr;
  if (!g_application_register(application, nullptr, &error)) {
    g_warning("Failed to register: %s", error->message);
    *exit_status = 1;
    return TRUE;
  }

  if (page != nullptr) {
    // Forwarded to the running instance when there is one.
    g_action_group_activate_action(G_ACTION_GROUP(application), "open-page",
                                   g_variant_new_string(page));
  } else {
    g_application_activate(application);
  }
  *exit_status = 0;

  return TRUE;
}

// Implements GApplication::startup.
static void my_application_startup(GApplication* application) {
  G_APPLICATION_CLASS(my_application_parent_class)->startup(application);
  restore_session_backend();
  g_autoptr(GSimpleAction) open_page_action =
      g_simple_action_new("open-page", G_VARIANT_TYPE_STRING);
  g_signal_connect(open_page_action, "activate",
                   G_CALLBACK(open_page_action_cb), application);
  g_action_map_add_action(G_ACTION_MAP(application),
                          G_ACTION(open_page_action));
}

// Implements GApplication::shutdown.
static void my_application_shutdown(GApplication* application) {
  // MyApplication* self = MY_APPLICATION(object);

  // Perform any actions required at application shutdown.

  G_APPLICATION_CLASS(my_application_parent_class)->shutdown(application);
}

// Implements GObject::dispose.
static void my_application_dispose(GObject* object) {
  MyApplication* self = MY_APPLICATION(object);
  g_clear_pointer(&self->dart_entrypoint_arguments, g_strfreev);
  g_clear_pointer(&self->pending_page, g_free);
  g_clear_object(&self->shell_channel);
  G_OBJECT_CLASS(my_application_parent_class)->dispose(object);
}

static void my_application_class_init(MyApplicationClass* klass) {
  G_APPLICATION_CLASS(klass)->activate = my_application_activate;
  G_APPLICATION_CLASS(klass)->local_command_line =
      my_application_local_command_line;
  G_APPLICATION_CLASS(klass)->startup = my_application_startup;
  G_APPLICATION_CLASS(klass)->shutdown = my_application_shutdown;
  G_OBJECT_CLASS(klass)->dispose = my_application_dispose;
}

static void my_application_init(MyApplication* self) {}

MyApplication* my_application_new() {
  // Set the program name to the application ID, which helps various systems
  // like GTK and desktop environments map this running application to its
  // corresponding .desktop file. This ensures better integration by allowing
  // the application to be recognized beyond its binary name.
  g_set_prgname(APPLICATION_ID);

  prefer_x11_backend();
  return MY_APPLICATION(g_object_new(my_application_get_type(),
                                     "application-id", APPLICATION_ID, "flags",
                                     G_APPLICATION_DEFAULT_FLAGS, nullptr));
}
