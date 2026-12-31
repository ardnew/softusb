// Package sim exercises the portable core with a deterministic virtual native
// controller. It is not a USB transport or a substitute for native
// qualification.
package sim

import "github.com/ardnew/softusb/usb"

// Event is one native observation scheduled in logical ticks. Equal-time events
// preserve enqueue order. Payload models IN copyback at retirement, not Record.
// Result.Packets and Payload are borrowed and immutable until delivery.
type Event struct {
	At             uint64
	Token          usb.Token
	Result         usb.Result
	Record, Retire bool
	Payload        []byte
	live           bool
	sequence       uint64
}

// NativeRequest retains the native token/buffer until explicit retirement.
type NativeRequest struct {
	token  usb.Token
	buffer []byte
	live   bool
}

// Controller's event and native storage are exclusively caller-owned. There
// is no goroutine, host wall clock, or hidden queue. The logical owner advances
// time and marshals results; old tokens cannot write into a recycled buffer.
type Controller struct {
	Pool      *usb.Pool
	Events    []Event
	Requests  []NativeRequest
	Now       uint64
	Immediate bool
	Reject    usb.Code
	Cancels   uint32
	sequence  uint64
}

func (c *Controller) NativeUnits(
	_ usb.EndpointID,
	bytes, packets int,
) (uint32, usb.Code) {
	if bytes < 0 || packets < 0 {
		return 0, usb.Malformed
	}
	return 1, usb.OK
}

func (c *Controller) Submit(
	t usb.Token,
	_ usb.EndpointID,
	buffer []byte,
	_ int,
) usb.Code {
	if c.Pool == nil {
		return usb.InvalidState
	}
	free := -1
	for n := range c.Requests {
		if !c.Requests[n].live {
			free = n
			break
		}
	}
	if free < 0 {
		return usb.Exhausted
	}
	c.Requests[free] = NativeRequest{token: t, buffer: buffer, live: true}
	if c.Immediate {
		if code := c.Pool.Record(
			t,
			usb.Result{Bytes: len(buffer), Status: usb.OK},
		); code != usb.OK {
			return code
		}
		if code := c.Pool.Retire(t); code != usb.OK {
			return code
		}
		c.Requests[free] = NativeRequest{}
		if _, code := c.Pool.Peek(t); code != usb.InvalidState {
			return usb.AdapterFault
		}
	}
	if c.Reject != usb.OK {
		c.Requests[free] = NativeRequest{}
	}
	return c.Reject
}

func (c *Controller) Cancel(t usb.Token) usb.Code {
	for n := range c.Requests {
		if c.Requests[n].live && c.Requests[n].token == t {
			c.Cancels++
			return usb.OK
		}
	}
	return usb.Stale
}

func (c *Controller) Enqueue(event Event) usb.Code {
	if event.At < c.Now || c.sequence == ^uint64(0) {
		return usb.Malformed
	}
	for n := range c.Events {
		if !c.Events[n].live {
			c.sequence++
			event.sequence = c.sequence
			event.live = true
			c.Events[n] = event
			return usb.OK
		}
	}
	return usb.Exhausted
}

// Advance consumes each observation before delivery; on error it stops without
// discarding remaining events or manufacturing a terminal result.
func (c *Controller) Advance(to uint64) usb.Code {
	if to < c.Now || c.Pool == nil {
		return usb.Malformed
	}
	for {
		selected := -1
		for n := range c.Events {
			e := &c.Events[n]
			if !e.live || e.At > to {
				continue
			}
			if selected < 0 || e.At < c.Events[selected].At ||
				e.At == c.Events[selected].At &&
					e.sequence < c.Events[selected].sequence {
				selected = n
			}
		}
		if selected < 0 {
			c.Now = to
			return usb.OK
		}
		e := c.Events[selected]
		c.Events[selected] = Event{}
		c.Now = e.At
		if e.Record {
			if code := c.Pool.Record(e.Token, e.Result); code != usb.OK {
				return code
			}
		}
		if e.Retire {
			native := -1
			for n := range c.Requests {
				if c.Requests[n].live && c.Requests[n].token == e.Token {
					native = n
					break
				}
			}
			if native < 0 {
				return usb.Stale
			}
			buffer := c.Requests[native].buffer
			if len(e.Payload) > len(buffer) {
				return usb.Malformed
			}
			copy(
				buffer,
				e.Payload,
			) // Copyback finishes before announcing retirement.
			if code := c.Pool.Retire(e.Token); code != usb.OK {
				return code
			}
			c.Requests[native] = NativeRequest{}
		}
	}
}
