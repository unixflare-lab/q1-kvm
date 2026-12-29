#include "edid.h"
#include "log.h"
#include "video.h"

#include <stdio.h>
#include <stdbool.h>
#include <stdlib.h>
#include <stddef.h>
#include <string.h>
#include <fcntl.h>
#include <unistd.h>
#include <sys/ioctl.h>
#include <linux/i2c.h>
#include <linux/i2c-dev.h>
#include <linux/videodev2.h>
#include <errno.h>
#include <sys/klog.h>

#define MAX_EDID_SIZE 256
#define V4L_SUBDEV "/dev/v4l-subdev2"

int get_edid(uint8_t *edid, size_t max_size)
{
    if (edid == NULL)
    {
        errno = EINVAL;
        return -1;
    }

    if (max_size != 128 && max_size != 256)
    {
        errno = EINVAL;
        return -1;
    }

    int fd;
    struct v4l2_edid v4l2_edid;

    fd = open(V4L_SUBDEV, O_RDWR);
    if (fd < 0)
    {
        log_error("Failed to open device");
        return -1;
    }

    memset(&v4l2_edid, 0, sizeof(v4l2_edid));
    v4l2_edid.pad = 0;
    v4l2_edid.start_block = 0;
    v4l2_edid.blocks = 2;
    v4l2_edid.edid = edid;

    if (ioctl(fd, VIDIOC_G_EDID, &v4l2_edid) < 0)
    {
        log_error("Failed to get EDID");
        close(fd);
        return -1;
    }

    close(fd);
    return v4l2_edid.blocks * 128;
}

static void fix_edid_checksum(uint8_t *edid, size_t size)
{
    for (size_t block = 0; block < size / 128; block++)
    {
        uint8_t sum = 0;
        for (int i = 0; i < 127; i++)
        {
            sum += edid[block * 128 + i];
        }
        edid[block * 128 + 127] = (uint8_t)(256 - sum);
    }
}

// HDMI_RX_HDMI_SETUP_CTRL of the RK628. Bit 0 drives the hot plug detect line.
#define RK628_I2C_DEV "/dev/i2c-1"
#define RK628_I2C_ADDR 0x50
#define RK628_HDMI_SETUP_CTRL 0x30000
#define RK628_HOT_PLUG_DETECT 1u

static int rk628_read_setup(int i2c, uint32_t *value)
{
    uint32_t reg = RK628_HDMI_SETUP_CTRL;
    struct i2c_msg msgs[2] = {
        {.addr = RK628_I2C_ADDR, .flags = 0, .len = sizeof(reg), .buf = (uint8_t *)&reg},
        {.addr = RK628_I2C_ADDR, .flags = I2C_M_RD, .len = sizeof(*value), .buf = (uint8_t *)value},
    };
    struct i2c_rdwr_ioctl_data xfer = {.msgs = msgs, .nmsgs = 2};
    return ioctl(i2c, I2C_RDWR, &xfer) < 0 ? -1 : 0;
}

static bool rk628_hpd_is_high(void)
{
    uint32_t value = 0;
    int i2c = open(RK628_I2C_DEV, O_RDWR | O_CLOEXEC);
    if (i2c < 0)
        return false;
    int ret = rk628_read_setup(i2c, &value);
    close(i2c);
    return ret == 0 && (value & RK628_HOT_PLUG_DETECT);
}

static int rk628_raise_hpd(void)
{
    uint32_t msg[2] = {RK628_HDMI_SETUP_CTRL, 0};
    int i2c = open(RK628_I2C_DEV, O_RDWR | O_CLOEXEC);
    if (i2c < 0)
        return -1;
    int ret = rk628_read_setup(i2c, &msg[1]);
    if (ret == 0 && !(msg[1] & RK628_HOT_PLUG_DETECT))
    {
        msg[1] |= RK628_HOT_PLUG_DETECT;
        struct i2c_msg write = {.addr = RK628_I2C_ADDR, .flags = 0, .len = sizeof(msg), .buf = (uint8_t *)msg};
        struct i2c_rdwr_ioctl_data xfer = {.msgs = &write, .nmsgs = 1};
        ret = ioctl(i2c, I2C_RDWR, &xfer) < 0 ? -1 : 0;
    }
    close(i2c);
    return ret;
}

// On the RK628F, S_EDID pulls HPD low and leaves it there. The driver raises it
// only when the source drops and restores its 5 V supply, and many sources keep
// 5 V on. Raise HPD here so the source reads the new EDID.
static void q1_finish_edid_change(int fd, bool was_visible)
{
    // A visible display must stay away long enough for the source to notice.
    for (int waited_ms = 0; was_visible && waited_ms < 2000; waited_ms += 100)
    {
        struct v4l2_control power = {.id = V4L2_CID_DV_RX_POWER_PRESENT};
        if (ioctl(fd, VIDIOC_G_CTRL, &power) == 0 && power.value == 0)
            return; // The driver raises HPD when the source returns.
        usleep(100000);
    }
    if (rk628_raise_hpd() != 0)
        log_error("Failed to raise HPD after the EDID change: %s", strerror(errno));
}

int set_edid(uint8_t *edid, size_t size)
{
    if (edid == NULL)
    {
        errno = EINVAL;
        return -1;
    }

    if (size != 0 && size != 128 && size != 256)
    {
        errno = EINVAL;
        return -1;
    }

    int fd;
    struct v4l2_edid v4l2_edid;

    fd = open(V4L_SUBDEV, O_RDWR);
    if (fd < 0)
    {
        log_error("Failed to open device");
        return -1;
    }

    if (size > 0)
    {
        fix_edid_checksum(edid, size);
    }

    memset(&v4l2_edid, 0, sizeof(v4l2_edid));
    v4l2_edid.pad = 0;
    v4l2_edid.start_block = 0;
    v4l2_edid.blocks = size / 128;
    v4l2_edid.edid = edid;

    const bool q1 = has_q1_capture_sku();
    const bool was_visible = q1 && rk628_hpd_is_high();

    if (ioctl(fd, VIDIOC_S_EDID, &v4l2_edid) < 0)
    {
        log_error("Failed to set EDID");
        close(fd);
        return -1;
    }

    if (q1 && size > 0)
        q1_finish_edid_change(fd, was_visible);

    close(fd);
    return 0;
}

const char *videoc_log_status()
{
    int fd;
    char *buffer = NULL;

    fd = open(V4L_SUBDEV, O_RDWR);
    if (fd < 0)
    {
        log_error("Failed to open device");
        return NULL;
    }

    if (ioctl(fd, VIDIOC_LOG_STATUS) == -1)
    {
        log_error("VIDIOC_LOG_STATUS failed");
        close(fd);
        return NULL;
    }

    close(fd);

    char buf[40960];
    int len = -1;

    len = klogctl(3, buf, sizeof(buf) - 1);

    if (len >= 0)
    {
        bool found_status = false;
        char *p = buf;
        char *q;

        buf[len] = 0;
        while ((q = strstr(p, "START STATUS")))
        {
            found_status = true;
            p = q + 1;
        }
        if (found_status)
        {
            while (p > buf && *p != '<')
                p--;
            q = p;
            while ((q = strstr(q, "<6>")))
            {
                memcpy(q, "   ", 3);
            }
        }
        buffer = strdup(p);
        if (buffer == NULL)
        {
            log_error("Failed to allocate memory for status");
            return NULL;
        }
        return buffer;
    }
    else
    {
        log_error("Failed to read kernel log");
        return NULL;
    }

}
