#ifndef RUNNER_DESKTOP_TEXTURE_H_
#define RUNNER_DESKTOP_TEXTURE_H_

#include <flutter_linux/flutter_linux.h>

// Registers the "dev.devicebridge/linux_desktop" channel and the remote
// desktop shared-memory texture.
void desktop_texture_register(FlPluginRegistrar* registrar);

#endif  // RUNNER_DESKTOP_TEXTURE_H_
