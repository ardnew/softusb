#ifndef SOFTUSB_DARWIN_BRIDGE_H
#define SOFTUSB_DARWIN_BRIDGE_H

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct SoftUSBSession SoftUSBSession;
typedef struct SoftUSBInterface SoftUSBInterface;
typedef struct SoftUSBRequest SoftUSBRequest;

int32_t softusb_enumerate(uint64_t *ids, size_t capacity, size_t *count,
                          int64_t *cause);
typedef struct SoftUSBDeviceSummary {
  uint64_t registry_id;
  uint32_t location_id;
  uint16_t bcd_usb;
  uint16_t vendor_id;
  uint16_t product_id;
  uint16_t bcd_device;
  uint8_t address;
  uint8_t device_class;
  uint8_t device_subclass;
  uint8_t device_protocol;
  uint8_t max_packet_size0;
  uint8_t num_configurations;
  uint8_t native_speed;
  char manufacturer[128];
  char product[128];
  char serial[128];
} SoftUSBDeviceSummary;

int32_t softusb_inspect_device(uint64_t registry_id,
                               SoftUSBDeviceSummary *summary, int64_t *cause);
int32_t softusb_inspect_config(uint64_t registry_id, uint8_t index,
                               uint8_t *descriptor, size_t capacity,
                               size_t *length, int64_t *cause);
SoftUSBSession *softusb_session_open(uint64_t registry_id, uint64_t *address,
                                     uint32_t *speed, int64_t *cause);
void softusb_session_sync_queue(SoftUSBSession *session);
void softusb_session_destroy(SoftUSBSession *session);
int32_t softusb_session_current_frame(SoftUSBSession *session,
                                      uint64_t *frame, int64_t *cause);
int32_t softusb_session_configuration(SoftUSBSession *session, uint8_t *value,
                                      uint8_t *descriptor, size_t capacity,
                                      size_t *length, int64_t *cause);
int32_t softusb_session_configure(SoftUSBSession *session, uint8_t value,
                                  int64_t *cause);
SoftUSBInterface *softusb_interface_open(SoftUSBSession *session,
                                         uint8_t number, uint8_t alternate,
                                         int64_t *cause);
int32_t softusb_interface_idle_timeout(SoftUSBInterface *interface,
                                       double *seconds, int64_t *cause);
int32_t softusb_interface_set_idle_timeout(SoftUSBInterface *interface,
                                           double seconds, int64_t *cause);
int32_t softusb_interface_descriptor(SoftUSBInterface *interface,
                                     uint8_t *number, uint8_t *alternate,
                                     int64_t *cause);
int32_t softusb_interface_select_alternate(SoftUSBInterface *interface,
                                           uint8_t alternate, int64_t *cause);
void softusb_interface_destroy(SoftUSBInterface *interface);
void *softusb_pipe_copy(SoftUSBInterface *interface, uint8_t endpoint,
                        int64_t *cause);
int32_t softusb_pipe_abort(void *pipe, int64_t *cause);
int32_t softusb_pipe_clear_stall(void *pipe, int64_t *cause);
int32_t softusb_device_abort(SoftUSBSession *session, int64_t *cause);

SoftUSBRequest *softusb_request_create(SoftUSBSession *session,
                                       uint32_t native_slot,
                                       size_t buffer_length,
                                       uint32_t max_frames,
                                       uint64_t callback_id, int64_t *cause);
void softusb_request_destroy(SoftUSBRequest *request);
int32_t softusb_request_copy_in(SoftUSBRequest *request, const void *source,
                                size_t length, int64_t *cause);
int32_t softusb_request_copy_out(SoftUSBRequest *request, void *destination,
                                 size_t offset, size_t length, int64_t *cause);
int32_t softusb_request_submit_pipe(SoftUSBRequest *request, void *pipe,
                                    uint32_t pool_slot, uint64_t generation,
                                    double timeout_seconds, int64_t *cause);
int32_t softusb_request_submit_control(SoftUSBRequest *request,
                                       uint8_t request_type,
                                       uint8_t request_code, uint16_t value,
                                       uint16_t index, uint16_t length,
                                       uint32_t pool_slot, uint64_t generation,
                                       double timeout_seconds, int64_t *cause);
int32_t softusb_request_submit_iso(SoftUSBRequest *request, void *pipe,
                                   const uint32_t *packet_lengths,
                                   uint32_t packet_count, uint64_t first_frame,
                                   uint32_t pool_slot, uint64_t generation,
                                   int64_t *cause);
int32_t softusb_request_iso_result(SoftUSBRequest *request, uint32_t ordinal,
                                   uint32_t *requested, uint32_t *completed,
                                   int32_t *status, int64_t *cause);

void softusb_object_release(void *object);

#ifdef __cplusplus
}
#endif
#endif
