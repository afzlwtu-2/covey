// Remote desktop texture for the Linux app. `covey-core desktop attach
// --render shm:PATH` decodes video (VA-API through GStreamer) into a
// double-buffered RGBA file; this texture maps that file and hands the
// newest complete frame to Flutter. Dart only forwards small "frame ready"
// notifications, so video never passes through Dart.
#include "desktop_texture.h"

#include <fcntl.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>

#include <map>
#include <string>
#include <vector>

namespace {

constexpr size_t kHeader = 64;

struct _CoveyDesktopTexture {
  FlPixelBufferTexture parent_instance;
  std::string* path;
  int fd;
  uint8_t* map;
  size_t map_size;
  std::vector<uint8_t>* pixels;
};

G_DECLARE_FINAL_TYPE(CoveyDesktopTexture, covey_desktop_texture, COVEY, DESKTOP_TEXTURE,
                     FlPixelBufferTexture)
G_DEFINE_TYPE(CoveyDesktopTexture, covey_desktop_texture,
              fl_pixel_buffer_texture_get_type())

uint32_t read_u32(const uint8_t* p) {
  uint32_t v;
  memcpy(&v, p, sizeof v);
  return v;  // little-endian host, as written by the Go side
}

void unmap(CoveyDesktopTexture* self) {
  if (self->map != nullptr) munmap(self->map, self->map_size);
  self->map = nullptr;
  self->map_size = 0;
}

gboolean copy_pixels(FlPixelBufferTexture* texture, const uint8_t** out,
                     uint32_t* width, uint32_t* height, GError** error) {
  CoveyDesktopTexture* self = COVEY_DESKTOP_TEXTURE(texture);
  if (self->fd < 0) {
    self->fd = open(self->path->c_str(), O_RDONLY | O_CLOEXEC);
    if (self->fd < 0) {
      g_set_error(error, G_IO_ERROR, G_IO_ERROR_NOT_FOUND, "no frame yet");
      return FALSE;
    }
  }
  struct stat st;
  if (fstat(self->fd, &st) != 0 || static_cast<size_t>(st.st_size) < kHeader) {
    g_set_error(error, G_IO_ERROR, G_IO_ERROR_FAILED, "no frame yet");
    return FALSE;
  }
  // The writer resizes the file when the stream size changes: remap.
  if (static_cast<size_t>(st.st_size) != self->map_size) {
    unmap(self);
    void* m = mmap(nullptr, st.st_size, PROT_READ, MAP_SHARED, self->fd, 0);
    if (m == MAP_FAILED) {
      g_set_error(error, G_IO_ERROR, G_IO_ERROR_FAILED, "mmap failed");
      return FALSE;
    }
    self->map = static_cast<uint8_t*>(m);
    self->map_size = st.st_size;
  }
  if (memcmp(self->map, "DBRD", 4) != 0) {
    g_set_error(error, G_IO_ERROR, G_IO_ERROR_FAILED, "bad frame header");
    return FALSE;
  }
  uint32_t w = read_u32(self->map + 8), h = read_u32(self->map + 12);
  uint32_t front = read_u32(self->map + 16) & 1;
  size_t frame = static_cast<size_t>(w) * h * 4;
  if (w == 0 || h == 0 || kHeader + 2 * frame > self->map_size) {
    g_set_error(error, G_IO_ERROR, G_IO_ERROR_FAILED, "frame size changed");
    return FALSE;
  }
  // Copy out so the writer may reuse the buffer while Flutter uploads it.
  self->pixels->resize(frame);
  memcpy(self->pixels->data(), self->map + kHeader + front * frame, frame);
  *out = self->pixels->data();
  *width = w;
  *height = h;
  return TRUE;
}

void covey_desktop_texture_dispose(GObject* object) {
  CoveyDesktopTexture* self = COVEY_DESKTOP_TEXTURE(object);
  unmap(self);
  if (self->fd >= 0) close(self->fd);
  self->fd = -1;
  delete self->path;
  self->path = nullptr;
  delete self->pixels;
  self->pixels = nullptr;
  G_OBJECT_CLASS(covey_desktop_texture_parent_class)->dispose(object);
}

void covey_desktop_texture_class_init(CoveyDesktopTextureClass* klass) {
  FL_PIXEL_BUFFER_TEXTURE_CLASS(klass)->copy_pixels = copy_pixels;
  G_OBJECT_CLASS(klass)->dispose = covey_desktop_texture_dispose;
}

void covey_desktop_texture_init(CoveyDesktopTexture* self) {
  self->fd = -1;
  self->map = nullptr;
  self->map_size = 0;
  self->path = new std::string();
  self->pixels = new std::vector<uint8_t>();
}

struct Plugin {
  FlTextureRegistrar* registrar;
  std::map<int64_t, FlTexture*> textures;
};

Plugin* plugin = nullptr;

FlMethodResponse* handle(FlMethodCall* call) {
  const gchar* method = fl_method_call_get_name(call);
  FlValue* args = fl_method_call_get_args(call);
  if (strcmp(method, "open") == 0) {
    FlValue* path = args ? fl_value_lookup_string(args, "path") : nullptr;
    if (path == nullptr || fl_value_get_type(path) != FL_VALUE_TYPE_STRING) {
      return FL_METHOD_RESPONSE(
          fl_method_error_response_new("bad_args", "path required", nullptr));
    }
    CoveyDesktopTexture* t =
        COVEY_DESKTOP_TEXTURE(g_object_new(covey_desktop_texture_get_type(), nullptr));
    *t->path = fl_value_get_string(path);
    FlTexture* texture = FL_TEXTURE(t);
    fl_texture_registrar_register_texture(plugin->registrar, texture);
    int64_t id = fl_texture_get_id(texture);
    plugin->textures[id] = texture;
    return FL_METHOD_RESPONSE(
        fl_method_success_response_new(fl_value_new_int(id)));
  }
  FlValue* idv = args ? fl_value_lookup_string(args, "id") : nullptr;
  if (idv == nullptr || fl_value_get_type(idv) != FL_VALUE_TYPE_INT) {
    return FL_METHOD_RESPONSE(
        fl_method_error_response_new("bad_args", "id required", nullptr));
  }
  auto it = plugin->textures.find(fl_value_get_int(idv));
  if (it == plugin->textures.end()) {
    return FL_METHOD_RESPONSE(fl_method_success_response_new(nullptr));
  }
  if (strcmp(method, "frame") == 0) {
    fl_texture_registrar_mark_texture_frame_available(plugin->registrar,
                                                      it->second);
  } else if (strcmp(method, "close") == 0) {
    fl_texture_registrar_unregister_texture(plugin->registrar, it->second);
    g_object_unref(it->second);
    plugin->textures.erase(it);
  } else {
    return FL_METHOD_RESPONSE(fl_method_not_implemented_response_new());
  }
  return FL_METHOD_RESPONSE(fl_method_success_response_new(nullptr));
}

void on_call(FlMethodChannel* channel, FlMethodCall* call, gpointer) {
  g_autoptr(FlMethodResponse) response = handle(call);
  fl_method_call_respond(call, response, nullptr);
}

}  // namespace

void desktop_texture_register(FlPluginRegistrar* registrar) {
  plugin = new Plugin{fl_plugin_registrar_get_texture_registrar(registrar), {}};
  g_autoptr(FlStandardMethodCodec) codec = fl_standard_method_codec_new();
  FlMethodChannel* channel = fl_method_channel_new(
      fl_plugin_registrar_get_messenger(registrar),
      "dev.covey/linux_desktop", FL_METHOD_CODEC(codec));
  fl_method_channel_set_method_call_handler(channel, on_call, nullptr, nullptr);
}
