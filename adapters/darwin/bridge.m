#import <Foundation/Foundation.h>
#import <IOKit/IOCFPlugIn.h>
#import <IOKit/IOKitLib.h>
#import <IOKit/usb/IOUSBLib.h>
#import <IOKit/usb/USB.h>
#import <IOUSBHost/IOUSBHost.h>
#import <IOUSBHost/IOUSBHostDevice.h>
#import <IOUSBHost/IOUSBHostInterface.h>
#import <IOUSBHost/IOUSBHostPipe.h>
#include <dispatch/dispatch.h>
#include <stdlib.h>
#include <string.h>

#include "bridge.h"

// Go classifies stable IOReturn values without a C call per packet.
_Static_assert((uint32_t)kIOReturnAborted == 0xe00002ebu,
               "kIOReturnAborted ABI");
_Static_assert((uint32_t)kIOReturnNoDevice == 0xe00002c0u,
               "kIOReturnNoDevice ABI");
_Static_assert((uint32_t)kIOReturnNotAttached == 0xe00002d9u,
               "kIOReturnNotAttached ABI");
_Static_assert((uint32_t)kIOReturnTimeout == 0xe00002d6u,
               "kIOReturnTimeout ABI");
_Static_assert((uint32_t)kIOUSBTransactionTimeout == 0xe0004051u,
               "kIOUSBTransactionTimeout ABI");
_Static_assert((uint32_t)kIOUSBPipeStalled == 0xe000404fu,
               "kIOUSBPipeStalled ABI");
_Static_assert((uint32_t)kIOReturnNoMemory == 0xe00002bdu,
               "kIOReturnNoMemory ABI");
_Static_assert((uint32_t)kIOReturnNoBandwidth == 0xe00002ecu,
               "kIOReturnNoBandwidth ABI");
_Static_assert((uint32_t)kIOReturnBusy == 0xe00002d5u, "kIOReturnBusy ABI");

extern void softusbGoEvent(uint64_t callbackID, uint32_t poolSlot,
                           uint32_t nativeSlot, uint64_t generation,
                           int32_t status, uint64_t bytes);

@interface SoftUSBSessionObject : NSObject
@property(nonatomic, strong) IOUSBHostDevice *device;
@property(nonatomic, strong) dispatch_queue_t queue;
@property(nonatomic) uint64_t registryID;
@end

@interface SoftUSBInterfaceObject : NSObject
@property(nonatomic, strong) IOUSBHostInterface *interface;
@end

@interface SoftUSBRequestObject : NSObject
@property(nonatomic, strong) SoftUSBSessionObject *session;
@property(nonatomic, strong) NSMutableData *data;
@property(nonatomic, copy) IOUSBHostCompletionHandler completion;
@property(nonatomic, copy) IOUSBHostIsochronousCompletionHandler isoCompletion;
@property(nonatomic) IOUSBHostIsochronousFrame *frames;
@property(nonatomic) uint32_t nativeSlot;
@property(nonatomic) uint32_t maxFrames;
@property(nonatomic) uint32_t frameCount;
@property(nonatomic) uint32_t poolSlot;
@property(nonatomic) uint64_t callbackID;
@property(nonatomic) uint64_t generation;
@property(nonatomic) NSUInteger length;
@end

@implementation SoftUSBSessionObject
@end
@implementation SoftUSBInterfaceObject
@end
@implementation SoftUSBRequestObject
- (void)dealloc {
  free(_frames);
}
@end

static void softusb_set_cause(int64_t *cause, int64_t value) {
  if (cause != NULL)
    *cause = value;
}

static io_service_t softusb_service_for_id(uint64_t registryID) {
  CFMutableDictionaryRef matching = IORegistryEntryIDMatching(registryID);
  if (matching == NULL)
    return IO_OBJECT_NULL;
  return IOServiceGetMatchingService(kIOMainPortDefault, matching);
}

static int32_t softusb_speed_for_service(io_service_t service,
                                         uint32_t *speed) {
  if (speed == NULL)
    return kIOReturnBadArgument;
  CFTypeRef property = IORegistryEntryCreateCFProperty(
      service, (__bridge CFStringRef)IOUSBHostMatchingPropertyKeySpeed,
      kCFAllocatorDefault, 0);
  if (property == NULL || CFGetTypeID(property) != CFNumberGetTypeID()) {
    if (property != NULL)
      CFRelease(property);
    return kIOReturnNotFound;
  }
  int32_t nativeSpeed = 0;
  Boolean ok = CFNumberGetValue((CFNumberRef)property, kCFNumberSInt32Type,
                                &nativeSpeed);
  CFRelease(property);
  if (!ok)
    return kIOReturnBadArgument;
  switch (nativeSpeed) {
  case IOUSBHostCIDeviceSpeedLow:
    *speed = 1;
    return kIOReturnSuccess;
  case IOUSBHostCIDeviceSpeedFull:
    *speed = 2;
    return kIOReturnSuccess;
  case IOUSBHostCIDeviceSpeedHigh:
    *speed = 3;
    return kIOReturnSuccess;
  default:
    return kIOReturnUnsupported;
  }
}

static bool softusb_u64_property(io_service_t service, CFStringRef key,
                                 uint64_t *out) {
  CFTypeRef property =
      IORegistryEntryCreateCFProperty(service, key, kCFAllocatorDefault, 0);
  if (property == NULL || CFGetTypeID(property) != CFNumberGetTypeID()) {
    if (property != NULL)
      CFRelease(property);
    return false;
  }
  int64_t value = 0;
  Boolean ok =
      CFNumberGetValue((CFNumberRef)property, kCFNumberSInt64Type, &value);
  CFRelease(property);
  if (!ok || value < 0)
    return false;
  *out = (uint64_t)value;
  return true;
}

static void softusb_str_property(io_service_t service, CFStringRef key,
                                 char *out, size_t capacity) {
  if (out == NULL || capacity == 0)
    return;
  out[0] = '\0';
  CFTypeRef property =
      IORegistryEntryCreateCFProperty(service, key, kCFAllocatorDefault, 0);
  if (property == NULL || CFGetTypeID(property) != CFStringGetTypeID()) {
    if (property != NULL)
      CFRelease(property);
    return;
  }
  CFStringGetCString((CFStringRef)property, out, (CFIndex)capacity,
                     kCFStringEncodingUTF8);
  CFRelease(property);
}

int32_t softusb_inspect_device(uint64_t registry_id,
                               SoftUSBDeviceSummary *summary, int64_t *cause) {
  if (summary == NULL) {
    softusb_set_cause(cause, kIOReturnBadArgument);
    return kIOReturnBadArgument;
  }
  memset(summary, 0, sizeof(*summary));
  summary->registry_id = registry_id;
  io_service_t service = softusb_service_for_id(registry_id);
  if (service == IO_OBJECT_NULL) {
    softusb_set_cause(cause, kIOReturnNoDevice);
    return kIOReturnNoDevice;
  }
  uint64_t value = 0;
  if (softusb_u64_property(service, CFSTR("locationID"), &value))
    summary->location_id = (uint32_t)value;
  if (softusb_u64_property(service, CFSTR("bcdUSB"), &value))
    summary->bcd_usb = (uint16_t)value;
  if (softusb_u64_property(service, CFSTR("idVendor"), &value))
    summary->vendor_id = (uint16_t)value;
  if (softusb_u64_property(service, CFSTR("idProduct"), &value))
    summary->product_id = (uint16_t)value;
  if (softusb_u64_property(service, CFSTR("bcdDevice"), &value))
    summary->bcd_device = (uint16_t)value;
  if (softusb_u64_property(service, CFSTR("USB Address"), &value))
    summary->address = (uint8_t)value;
  if (softusb_u64_property(service, CFSTR("bDeviceClass"), &value))
    summary->device_class = (uint8_t)value;
  if (softusb_u64_property(service, CFSTR("bDeviceSubClass"), &value))
    summary->device_subclass = (uint8_t)value;
  if (softusb_u64_property(service, CFSTR("bDeviceProtocol"), &value))
    summary->device_protocol = (uint8_t)value;
  if (softusb_u64_property(service, CFSTR("bMaxPacketSize0"), &value))
    summary->max_packet_size0 = (uint8_t)value;
  if (softusb_u64_property(service, CFSTR("bNumConfigurations"), &value))
    summary->num_configurations = (uint8_t)value;
  if (softusb_u64_property(
          service, (__bridge CFStringRef)IOUSBHostMatchingPropertyKeySpeed,
          &value))
    summary->native_speed = (uint8_t)value;
  softusb_str_property(service, CFSTR("USB Vendor Name"), summary->manufacturer,
                       sizeof(summary->manufacturer));
  softusb_str_property(service, CFSTR("USB Product Name"), summary->product,
                       sizeof(summary->product));
  softusb_str_property(service, CFSTR("USB Serial Number"), summary->serial,
                       sizeof(summary->serial));
  IOObjectRelease(service);
  softusb_set_cause(cause, kIOReturnSuccess);
  return kIOReturnSuccess;
}

int32_t softusb_inspect_config(uint64_t registry_id, uint8_t index,
                               uint8_t *descriptor, size_t capacity,
                               size_t *length, int64_t *cause) {
  if (length == NULL) {
    softusb_set_cause(cause, kIOReturnBadArgument);
    return kIOReturnBadArgument;
  }
  *length = 0;
  io_service_t service = softusb_service_for_id(registry_id);
  if (service == IO_OBJECT_NULL) {
    softusb_set_cause(cause, kIOReturnNoDevice);
    return kIOReturnNoDevice;
  }
  IOCFPlugInInterface **plugIn = NULL;
  SInt32 score = 0;
  kern_return_t kr = IOCreatePlugInInterfaceForService(
      service, kIOUSBDeviceUserClientTypeID, kIOCFPlugInInterfaceID, &plugIn,
      &score);
  IOObjectRelease(service);
  if (kr != KERN_SUCCESS || plugIn == NULL) {
    int32_t status =
        kr != KERN_SUCCESS ? (int32_t)kr : (int32_t)kIOReturnError;
    softusb_set_cause(cause, status);
    return status;
  }
  IOUSBDeviceInterface **dev = NULL;
  HRESULT hr = (*plugIn)->QueryInterface(
      plugIn, CFUUIDGetUUIDBytes(kIOUSBDeviceInterfaceID), (LPVOID *)&dev);
  IODestroyPlugInInterface(plugIn);
  if (hr != S_OK || dev == NULL) {
    softusb_set_cause(cause, kIOReturnUnsupported);
    return kIOReturnUnsupported;
  }
  IOUSBConfigurationDescriptorPtr cfg = NULL;
  IOReturn ret = (*dev)->GetConfigurationDescriptorPtr(dev, index, &cfg);
  if (ret != kIOReturnSuccess || cfg == NULL) {
    (*dev)->Release(dev);
    int32_t status =
        ret != kIOReturnSuccess ? (int32_t)ret : (int32_t)kIOReturnNotFound;
    softusb_set_cause(cause, status);
    return status;
  }
  size_t total = (size_t)USBToHostWord(cfg->wTotalLength);
  *length = total;
  if (descriptor != NULL && capacity >= total) {
    memcpy(descriptor, cfg, total);
  } else if (descriptor != NULL) {
    (*dev)->Release(dev);
    softusb_set_cause(cause, kIOReturnNoSpace);
    return kIOReturnNoSpace;
  }
  (*dev)->Release(dev);
  softusb_set_cause(cause, kIOReturnSuccess);
  return kIOReturnSuccess;
}

int32_t softusb_enumerate(uint64_t *ids, size_t capacity, size_t *count,
                          int64_t *cause) {
  if (count == NULL)
    return kIOReturnBadArgument;
  *count = 0;
  CFMutableDictionaryRef matching = IOServiceMatching("IOUSBHostDevice");
  if (matching == NULL)
    return kIOReturnNoMemory;
  io_iterator_t iterator = IO_OBJECT_NULL;
  kern_return_t status =
      IOServiceGetMatchingServices(kIOMainPortDefault, matching, &iterator);
  if (status != KERN_SUCCESS) {
    softusb_set_cause(cause, status);
    return status;
  }
  io_service_t service;
  size_t required = 0;
  while ((service = IOIteratorNext(iterator)) != IO_OBJECT_NULL) {
    uint64_t registryID = 0;
    kern_return_t itemStatus =
        IORegistryEntryGetRegistryEntryID(service, &registryID);
    IOObjectRelease(service);
    if (itemStatus != KERN_SUCCESS) {
      IOObjectRelease(iterator);
      softusb_set_cause(cause, itemStatus);
      return itemStatus;
    }
    if (ids != NULL && required < capacity)
      ids[required] = registryID;
    required++;
  }
  IOObjectRelease(iterator);
  *count = required;
  if (required > capacity && ids != NULL) {
    softusb_set_cause(cause, kIOReturnNoSpace);
    return kIOReturnNoSpace;
  }
  softusb_set_cause(cause, kIOReturnSuccess);
  return kIOReturnSuccess;
}

SoftUSBSession *softusb_session_open(uint64_t registry_id, uint64_t *address,
                                     uint32_t *speed, int64_t *cause) {
  @autoreleasepool {
    io_service_t service = softusb_service_for_id(registry_id);
    if (service == IO_OBJECT_NULL) {
      softusb_set_cause(cause, kIOReturnNoDevice);
      return NULL;
    }
    uint32_t nativeSpeed = 0;
    int32_t status = softusb_speed_for_service(service, &nativeSpeed);
    if (status != kIOReturnSuccess) {
      IOObjectRelease(service);
      softusb_set_cause(cause, status);
      return NULL;
    }
    SoftUSBSessionObject *session = [SoftUSBSessionObject new];
    session.registryID = registry_id;
    session.queue = dispatch_queue_create("github.com.ardnew.softusb.darwin.io",
                                          DISPATCH_QUEUE_SERIAL);
    NSError *error = nil;
    // Options 0 deliberately excludes the device-capture option.
    session.device = [[IOUSBHostDevice alloc] initWithIOService:service
                                                        options:0
                                                          queue:session.queue
                                                          error:&error
                                                interestHandler:nil];
    IOObjectRelease(service);
    if (session.device == nil) {
      softusb_set_cause(cause, error == nil ? kIOReturnError : error.code);
      return NULL;
    }
    if (address != NULL)
      *address = session.device.deviceAddress;
    if (speed != NULL)
      *speed = nativeSpeed;
    softusb_set_cause(cause, kIOReturnSuccess);
    return (SoftUSBSession *)CFBridgingRetain(session);
  }
}

void softusb_session_sync_queue(SoftUSBSession *opaque) {
  if (opaque == NULL)
    return;
  SoftUSBSessionObject *session = (__bridge SoftUSBSessionObject *)opaque;
  dispatch_sync(session.queue, ^{
                });
}

void softusb_session_destroy(SoftUSBSession *opaque) {
  @autoreleasepool {
    if (opaque == NULL)
      return;
    SoftUSBSessionObject *session =
        (__bridge_transfer SoftUSBSessionObject *)opaque;
    [session.device destroy];
    session.device = nil;
    session.queue = nil;
  }
}
// IOUSBHostObject.frameNumberWithTime: returns the current frame, excluding
// microframes, and is the public frame query used for explicit ISO scheduling.
int32_t softusb_session_current_frame(SoftUSBSession *opaque, uint64_t *frame,
                                      int64_t *cause) {
  if (opaque == NULL || frame == NULL) {
    softusb_set_cause(cause, kIOReturnBadArgument);
    return kIOReturnBadArgument;
  }
  SoftUSBSessionObject *session = (__bridge SoftUSBSessionObject *)opaque;
  *frame = [session.device frameNumberWithTime:NULL];
  softusb_set_cause(cause, kIOReturnSuccess);
  return kIOReturnSuccess;
}

int32_t softusb_session_configuration(SoftUSBSession *opaque, uint8_t *value,
                                      uint8_t *descriptor, size_t capacity,
                                      size_t *length, int64_t *cause) {
  if (opaque == NULL || length == NULL)
    return kIOReturnBadArgument;
  SoftUSBSessionObject *session = (__bridge SoftUSBSessionObject *)opaque;
  const IOUSBConfigurationDescriptor *current =
      session.device.configurationDescriptor;
  if (current == NULL) {
    *length = 0;
    if (value != NULL)
      *value = 0;
    softusb_set_cause(cause, kIOReturnSuccess);
    return kIOReturnSuccess;
  }
  size_t total = OSSwapLittleToHostInt16(current->wTotalLength);
  if (total < sizeof(IOUSBConfigurationDescriptor)) {
    softusb_set_cause(cause, kIOReturnBadArgument);
    return kIOReturnBadArgument;
  }
  *length = total;
  if (value != NULL)
    *value = current->bConfigurationValue;
  if (descriptor != NULL) {
    if (capacity < total) {
      softusb_set_cause(cause, kIOReturnNoSpace);
      return kIOReturnNoSpace;
    }
    memcpy(descriptor, current, total);
  }
  softusb_set_cause(cause, kIOReturnSuccess);
  return kIOReturnSuccess;
}

int32_t softusb_session_configure(SoftUSBSession *opaque, uint8_t value,
                                  int64_t *cause) {
  @autoreleasepool {
    if (opaque == NULL)
      return kIOReturnBadArgument;
    SoftUSBSessionObject *session = (__bridge SoftUSBSessionObject *)opaque;
    NSError *error = nil;
    if (![session.device configureWithValue:value error:&error]) {
      int64_t nativeCause = error == nil ? kIOReturnError : error.code;
      softusb_set_cause(cause, nativeCause);
      return (int32_t)nativeCause;
    }
    softusb_set_cause(cause, kIOReturnSuccess);
    return kIOReturnSuccess;
  }
}

static Boolean softusb_is_child_of(io_service_t child, uint64_t registryID) {
  io_registry_entry_t current = child;
  for (unsigned depth = 0; depth < 64 && current != IO_OBJECT_NULL; depth++) {
    uint64_t id = 0;
    kern_return_t status = IORegistryEntryGetRegistryEntryID(current, &id);
    if (status == KERN_SUCCESS && id == registryID) {
      if (current != child)
        IOObjectRelease(current);
      return true;
    }
    io_registry_entry_t parent = IO_OBJECT_NULL;
    status = IORegistryEntryGetParentEntry(current, kIOServicePlane, &parent);
    if (current != child)
      IOObjectRelease(current);
    if (status != KERN_SUCCESS)
      return false;
    current = parent;
  }
  if (current != IO_OBJECT_NULL && current != child)
    IOObjectRelease(current);
  return false;
}

SoftUSBInterface *softusb_interface_open(SoftUSBSession *opaque, uint8_t number,
                                         uint8_t alternate, int64_t *cause) {
  @autoreleasepool {
    if (opaque == NULL) {
      softusb_set_cause(cause, kIOReturnBadArgument);
      return NULL;
    }
    SoftUSBSessionObject *session = (__bridge SoftUSBSessionObject *)opaque;
    CFMutableDictionaryRef matching = IOServiceMatching("IOUSBHostInterface");
    if (matching == NULL) {
      softusb_set_cause(cause, kIOReturnNoMemory);
      return NULL;
    }
    int32_t matchNumber = number;
    int32_t matchAlternate = alternate;
    CFNumberRef numberValue =
        CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &matchNumber);
    CFNumberRef alternateValue = CFNumberCreate(
        kCFAllocatorDefault, kCFNumberSInt32Type, &matchAlternate);
    if (numberValue == NULL || alternateValue == NULL) {
      if (numberValue != NULL)
        CFRelease(numberValue);
      if (alternateValue != NULL)
        CFRelease(alternateValue);
      CFRelease(matching);
      softusb_set_cause(cause, kIOReturnNoMemory);
      return NULL;
    }
    CFDictionarySetValue(
        matching,
        (__bridge const void *)IOUSBHostMatchingPropertyKeyInterfaceNumber,
        numberValue);
    CFDictionarySetValue(
        matching,
        (__bridge const void *)IOUSBHostInterfacePropertyKeyAlternateSetting,
        alternateValue);
    CFRelease(numberValue);
    CFRelease(alternateValue);
    io_iterator_t iterator = IO_OBJECT_NULL;
    kern_return_t status =
        IOServiceGetMatchingServices(kIOMainPortDefault, matching, &iterator);
    if (status != KERN_SUCCESS) {
      softusb_set_cause(cause, status);
      return NULL;
    }
    io_service_t service;
    SoftUSBInterfaceObject *result = nil;
    int64_t lastCause = kIOReturnNotFound;
    while ((service = IOIteratorNext(iterator)) != IO_OBJECT_NULL) {
      if (!softusb_is_child_of(service, session.registryID)) {
        IOObjectRelease(service);
        continue;
      }
      NSError *error = nil;
      IOUSBHostInterface *interface =
          [[IOUSBHostInterface alloc] initWithIOService:service
                                                options:0
                                                  queue:session.queue
                                                  error:&error
                                        interestHandler:nil];
      IOObjectRelease(service);
      if (interface == nil) {
        lastCause = error == nil ? kIOReturnError : error.code;
        continue;
      }
      const IOUSBInterfaceDescriptor *descriptor =
          interface.interfaceDescriptor;
      if (descriptor == NULL || descriptor->bInterfaceNumber != number ||
          descriptor->bAlternateSetting != alternate) {
        [interface destroy];
        continue;
      }
      result = [SoftUSBInterfaceObject new];
      result.interface = interface;
      break;
    }
    IOObjectRelease(iterator);
    if (result == nil) {
      softusb_set_cause(cause, lastCause);
      return NULL;
    }
    softusb_set_cause(cause, kIOReturnSuccess);
    return (SoftUSBInterface *)CFBridgingRetain(result);
  }
}

int32_t softusb_interface_descriptor(SoftUSBInterface *opaque, uint8_t *number,
                                     uint8_t *alternate, int64_t *cause) {
  if (opaque == NULL || number == NULL || alternate == NULL)
    return kIOReturnBadArgument;
  SoftUSBInterfaceObject *object = (__bridge SoftUSBInterfaceObject *)opaque;
  const IOUSBInterfaceDescriptor *descriptor =
      object.interface.interfaceDescriptor;
  if (descriptor == NULL) {
    softusb_set_cause(cause, kIOReturnNotFound);
    return kIOReturnNotFound;
  }
  *number = descriptor->bInterfaceNumber;
  *alternate = descriptor->bAlternateSetting;
  softusb_set_cause(cause, kIOReturnSuccess);
  return kIOReturnSuccess;
}
// IOUSBHostInterface.idleTimeout and setIdleTimeout:error: expose the requested
// delay before suspend after pipes go idle; neither forces suspend nor enables wake.
int32_t softusb_interface_idle_timeout(SoftUSBInterface *opaque,
                                       double *seconds, int64_t *cause) {
  if (opaque == NULL || seconds == NULL) {
    softusb_set_cause(cause, kIOReturnBadArgument);
    return kIOReturnBadArgument;
  }
  SoftUSBInterfaceObject *object = (__bridge SoftUSBInterfaceObject *)opaque;
  *seconds = object.interface.idleTimeout;
  softusb_set_cause(cause, kIOReturnSuccess);
  return kIOReturnSuccess;
}

int32_t softusb_interface_set_idle_timeout(SoftUSBInterface *opaque,
                                           double seconds, int64_t *cause) {
  @autoreleasepool {
    if (opaque == NULL) {
      softusb_set_cause(cause, kIOReturnBadArgument);
      return kIOReturnBadArgument;
    }
    SoftUSBInterfaceObject *object = (__bridge SoftUSBInterfaceObject *)opaque;
    NSError *error = nil;
    if (![object.interface setIdleTimeout:seconds error:&error]) {
      int64_t nativeCause = error == nil ? kIOReturnError : error.code;
      softusb_set_cause(cause, nativeCause);
      return (int32_t)nativeCause;
    }
    softusb_set_cause(cause, kIOReturnSuccess);
    return kIOReturnSuccess;
  }
}

int32_t softusb_interface_select_alternate(SoftUSBInterface *opaque,
                                           uint8_t alternate, int64_t *cause) {
  @autoreleasepool {
    if (opaque == NULL)
      return kIOReturnBadArgument;
    SoftUSBInterfaceObject *object = (__bridge SoftUSBInterfaceObject *)opaque;
    NSError *error = nil;
    if (![object.interface selectAlternateSetting:alternate error:&error]) {
      int64_t nativeCause = error == nil ? kIOReturnError : error.code;
      softusb_set_cause(cause, nativeCause);
      return (int32_t)nativeCause;
    }
    softusb_set_cause(cause, kIOReturnSuccess);
    return kIOReturnSuccess;
  }
}

void softusb_interface_destroy(SoftUSBInterface *opaque) {
  @autoreleasepool {
    if (opaque == NULL)
      return;
    SoftUSBInterfaceObject *object =
        (__bridge_transfer SoftUSBInterfaceObject *)opaque;
    [object.interface destroy];
    object.interface = nil;
  }
}

void *softusb_pipe_copy(SoftUSBInterface *opaque, uint8_t endpoint,
                        int64_t *cause) {
  @autoreleasepool {
    if (opaque == NULL) {
      softusb_set_cause(cause, kIOReturnBadArgument);
      return NULL;
    }
    SoftUSBInterfaceObject *object = (__bridge SoftUSBInterfaceObject *)opaque;
    NSError *error = nil;
    IOUSBHostPipe *pipe = [object.interface copyPipeWithAddress:endpoint
                                                          error:&error];
    if (pipe == nil) {
      softusb_set_cause(cause, error == nil ? kIOReturnError : error.code);
      return NULL;
    }
    softusb_set_cause(cause, kIOReturnSuccess);
    return (__bridge_retained void *)pipe;
  }
}

int32_t softusb_pipe_abort(void *opaque, int64_t *cause) {
  @autoreleasepool {
    if (opaque == NULL)
      return kIOReturnBadArgument;
    IOUSBHostPipe *pipe = (__bridge IOUSBHostPipe *)opaque;
    NSError *error = nil;
    if (![pipe abortWithError:&error]) {
      int64_t nativeCause = error == nil ? kIOReturnError : error.code;
      softusb_set_cause(cause, nativeCause);
      return (int32_t)nativeCause;
    }
    softusb_set_cause(cause, kIOReturnSuccess);
    return kIOReturnSuccess;
  }
}

int32_t softusb_pipe_clear_stall(void *opaque, int64_t *cause) {
  @autoreleasepool {
    if (opaque == NULL)
      return kIOReturnBadArgument;
    IOUSBHostPipe *pipe = (__bridge IOUSBHostPipe *)opaque;
    NSError *error = nil;
    if (![pipe clearStallWithError:&error]) {
      int64_t nativeCause = error == nil ? kIOReturnError : error.code;
      softusb_set_cause(cause, nativeCause);
      return (int32_t)nativeCause;
    }
    softusb_set_cause(cause, kIOReturnSuccess);
    return kIOReturnSuccess;
  }
}

int32_t softusb_device_abort(SoftUSBSession *opaque, int64_t *cause) {
  @autoreleasepool {
    if (opaque == NULL)
      return kIOReturnBadArgument;
    SoftUSBSessionObject *session = (__bridge SoftUSBSessionObject *)opaque;
    NSError *error = nil;
    if (![session.device
            abortDeviceRequestsWithOption:IOUSBHostAbortOptionSynchronous
                                    error:&error]) {
      int64_t nativeCause = error == nil ? kIOReturnError : error.code;
      softusb_set_cause(cause, nativeCause);
      return (int32_t)nativeCause;
    }
    softusb_set_cause(cause, kIOReturnSuccess);
    return kIOReturnSuccess;
  }
}

SoftUSBRequest *softusb_request_create(SoftUSBSession *opaque,
                                       uint32_t native_slot,
                                       size_t buffer_length,
                                       uint32_t max_frames,
                                       uint64_t callback_id, int64_t *cause) {
  @autoreleasepool {
    if (opaque == NULL || buffer_length > NSUIntegerMax ||
        (NSUInteger)max_frames > (NSUIntegerMax / sizeof(IOUSBHostIsochronousFrame))) {
      softusb_set_cause(cause, kIOReturnBadArgument);
      return NULL;
    }
    SoftUSBSessionObject *session = (__bridge SoftUSBSessionObject *)opaque;
    SoftUSBRequestObject *request = [SoftUSBRequestObject new];
    request.session = session;
    request.nativeSlot = native_slot;
    request.callbackID = callback_id;
    request.length = (NSUInteger)buffer_length;
    request.maxFrames = max_frames;
    NSError *error = nil;
    request.data = [session.device ioDataWithCapacity:(NSUInteger)buffer_length
                                                error:&error];
    if (request.data == nil) {
      softusb_set_cause(cause, error == nil ? kIOReturnNoMemory : error.code);
      return NULL;
    }
    if (max_frames != 0) {
      request.frames = calloc(max_frames, sizeof(IOUSBHostIsochronousFrame));
      if (request.frames == NULL) {
        softusb_set_cause(cause, kIOReturnNoMemory);
        return NULL;
      }
    }
    __unsafe_unretained SoftUSBRequestObject *unretainedRequest = request;
    request.completion = ^(IOReturn status, NSUInteger bytesTransferred) {
      softusbGoEvent(unretainedRequest.callbackID, unretainedRequest.poolSlot,
                     unretainedRequest.nativeSlot, unretainedRequest.generation,
                     (int32_t)status, (uint64_t)bytesTransferred);
    };
    request.isoCompletion = ^(IOReturn status,
                              IOUSBHostIsochronousFrame *frames) {
      NSUInteger transferred = 0;
      for (uint32_t i = 0; i < unretainedRequest.frameCount; i++)
        transferred += frames[i].completeCount;
      softusbGoEvent(unretainedRequest.callbackID, unretainedRequest.poolSlot,
                     unretainedRequest.nativeSlot, unretainedRequest.generation,
                     (int32_t)status, (uint64_t)transferred);
    };
    softusb_set_cause(cause, kIOReturnSuccess);
    return (SoftUSBRequest *)CFBridgingRetain(request);
  }
}

void softusb_request_destroy(SoftUSBRequest *opaque) {
  @autoreleasepool {
    if (opaque == NULL)
      return;
    SoftUSBRequestObject *request =
        (__bridge_transfer SoftUSBRequestObject *)opaque;
    request.completion = nil;
    request.isoCompletion = nil;
    request.data = nil;
    request.session = nil;
  }
}

int32_t softusb_request_copy_in(SoftUSBRequest *opaque, const void *source,
                                size_t length, int64_t *cause) {
  if (opaque == NULL || (length != 0 && source == NULL))
    return kIOReturnBadArgument;
  SoftUSBRequestObject *request = (__bridge SoftUSBRequestObject *)opaque;
  if (length != request.length)
    return kIOReturnBadArgument;
  if (length != 0)
    memcpy(request.data.mutableBytes, source, length);
  softusb_set_cause(cause, kIOReturnSuccess);
  return kIOReturnSuccess;
}

int32_t softusb_request_copy_out(SoftUSBRequest *opaque, void *destination,
                                 size_t offset, size_t length, int64_t *cause) {
  if (opaque == NULL || (length != 0 && destination == NULL))
    return kIOReturnBadArgument;
  SoftUSBRequestObject *request = (__bridge SoftUSBRequestObject *)opaque;
  if (offset > request.length || length > request.length - offset)
    return kIOReturnBadArgument;
  if (length != 0)
    memcpy(destination, (const uint8_t *)request.data.mutableBytes + offset,
           length);
  softusb_set_cause(cause, kIOReturnSuccess);
  return kIOReturnSuccess;
}

int32_t softusb_request_submit_pipe(SoftUSBRequest *request_opaque,
                                    void *pipe_opaque, uint32_t pool_slot,
                                    uint64_t generation, double timeout_seconds,
                                    int64_t *cause) {
  @autoreleasepool {
    if (request_opaque == NULL || pipe_opaque == NULL)
      return kIOReturnBadArgument;
    SoftUSBRequestObject *request =
        (__bridge SoftUSBRequestObject *)request_opaque;
    IOUSBHostPipe *pipe = (__bridge IOUSBHostPipe *)pipe_opaque;
    request.poolSlot = pool_slot;
    request.generation = generation;
    NSError *error = nil;
    BOOL accepted = [pipe enqueueIORequestWithData:request.data
                                 completionTimeout:timeout_seconds
                                             error:&error
                                 completionHandler:request.completion];
    if (!accepted) {
      int64_t nativeCause = error == nil ? kIOReturnError : error.code;
      softusb_set_cause(cause, nativeCause);
      return (int32_t)nativeCause;
    }
    softusb_set_cause(cause, kIOReturnSuccess);
    return kIOReturnSuccess;
  }
}

int32_t softusb_request_submit_control(SoftUSBRequest *request_opaque,
                                       uint8_t request_type,
                                       uint8_t request_code, uint16_t value,
                                       uint16_t index, uint16_t length,
                                       uint32_t pool_slot, uint64_t generation,
                                       double timeout_seconds, int64_t *cause) {
  @autoreleasepool {
    if (request_opaque == NULL)
      return kIOReturnBadArgument;
    SoftUSBRequestObject *request =
        (__bridge SoftUSBRequestObject *)request_opaque;
    SoftUSBSessionObject *session = request.session;
    if (session == nil || length != request.length)
      return kIOReturnBadArgument;
    IOUSBDeviceRequest deviceRequest = {0};
    deviceRequest.bmRequestType = request_type;
    deviceRequest.bRequest = request_code;
    deviceRequest.wValue = OSSwapHostToLittleInt16(value);
    deviceRequest.wIndex = OSSwapHostToLittleInt16(index);
    deviceRequest.wLength = OSSwapHostToLittleInt16(length);
    request.poolSlot = pool_slot;
    request.generation = generation;
    NSError *error = nil;
    BOOL accepted = [session.device enqueueDeviceRequest:deviceRequest
                                                    data:request.data
                                       completionTimeout:timeout_seconds
                                                   error:&error
                                       completionHandler:request.completion];
    if (!accepted) {
      int64_t nativeCause = error == nil ? kIOReturnError : error.code;
      softusb_set_cause(cause, nativeCause);
      return (int32_t)nativeCause;
    }
    softusb_set_cause(cause, kIOReturnSuccess);
    return kIOReturnSuccess;
  }
}

int32_t softusb_request_submit_iso(SoftUSBRequest *request_opaque,
                                   void *pipe_opaque,
                                   const uint32_t *packet_lengths,
                                   uint32_t packet_count, uint64_t first_frame,
                                   uint32_t pool_slot, uint64_t generation,
                                   int64_t *cause) {
  @autoreleasepool {
    if (request_opaque == NULL || pipe_opaque == NULL || packet_count == 0)
      return kIOReturnBadArgument;
    SoftUSBRequestObject *request =
        (__bridge SoftUSBRequestObject *)request_opaque;
    if (packet_count > request.maxFrames || packet_lengths == NULL)
      return kIOReturnBadArgument;
    IOUSBHostPipe *pipe = (__bridge IOUSBHostPipe *)pipe_opaque;
    size_t sum = 0;
    for (uint32_t i = 0; i < packet_count; i++) {
      if (packet_lengths[i] > SIZE_MAX - sum)
        return kIOReturnBadArgument;
      sum += packet_lengths[i];
      request.frames[i].status = kIOReturnInvalid;
      request.frames[i].requestCount = packet_lengths[i];
      request.frames[i].completeCount = 0;
    }
    if (sum != request.length)
      return kIOReturnBadArgument;
    request.poolSlot = pool_slot;
    request.generation = generation;
    request.frameCount = packet_count;
    NSError *error = nil;
    BOOL accepted = [pipe enqueueIORequestWithData:request.data
                                         frameList:request.frames
                                    frameListCount:packet_count
                                  firstFrameNumber:first_frame
                                             error:&error
                                 completionHandler:request.isoCompletion];
    if (!accepted) {
      int64_t nativeCause = error == nil ? kIOReturnError : error.code;
      softusb_set_cause(cause, nativeCause);
      return (int32_t)nativeCause;
    }
    softusb_set_cause(cause, kIOReturnSuccess);
    return kIOReturnSuccess;
  }
}

int32_t softusb_request_iso_result(SoftUSBRequest *opaque, uint32_t ordinal,
                                   uint32_t *requested, uint32_t *completed,
                                   int32_t *status, int64_t *cause) {
  if (opaque == NULL || requested == NULL || completed == NULL ||
      status == NULL)
    return kIOReturnBadArgument;
  SoftUSBRequestObject *request = (__bridge SoftUSBRequestObject *)opaque;
  if (ordinal >= request.frameCount)
    return kIOReturnBadArgument;
  *requested = request.frames[ordinal].requestCount;
  *completed = request.frames[ordinal].completeCount;
  *status = (int32_t)request.frames[ordinal].status;
  softusb_set_cause(cause, kIOReturnSuccess);
  return kIOReturnSuccess;
}

void softusb_object_release(void *object) {
  if (object != NULL)
    CFRelease((CFTypeRef)object);
}
