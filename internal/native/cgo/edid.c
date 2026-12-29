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
#include <pthread.h>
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

// The RK628 driver cannot make the display disappear for every source. S_EDID with
// no blocks pulls HPD low, but the bridge still answers on the DDC bus, and NVIDIA
// drivers then keep the display connected with its old modes. Moving the EDID away
// from its standard address as well makes the bridge look unplugged.
#define RK628_I2C_DEV "/dev/i2c-1"
#define RK628_I2C_ADDR 0x50
#define RK628_GRF_SYSTEM_CON0 0x0
#define RK628_EDID_ADAPTER_MASK 0x01e00000u // slave address offset [24:22], APB mode [21]
#define RK628_HDMI_SETUP_CTRL 0x30000
#define RK628_HOT_PLUG_DETECT 1u
#define Q1_AWAY_MS 2000
#define Q1_HPD_POLL_MS 20

static pthread_mutex_t q1_display_mutex = PTHREAD_MUTEX_INITIALIZER;
static bool q1_display_hidden;
static bool q1_hpd_thread_running;

static int rk628_update_bits(uint32_t reg, uint32_t mask, uint32_t value)
{
    int i2c = open(RK628_I2C_DEV, O_RDWR | O_CLOEXEC);
    if (i2c < 0)
        return -1;
    uint32_t msg[2] = {reg, 0};
    struct i2c_msg read[2] = {
        {.addr = RK628_I2C_ADDR, .flags = 0, .len = sizeof(msg[0]), .buf = (uint8_t *)&msg[0]},
        {.addr = RK628_I2C_ADDR, .flags = I2C_M_RD, .len = sizeof(msg[1]), .buf = (uint8_t *)&msg[1]},
    };
    struct i2c_rdwr_ioctl_data xfer = {.msgs = read, .nmsgs = 2};
    int ret = ioctl(i2c, I2C_RDWR, &xfer) < 0 ? -1 : 0;
    if (ret == 0 && (msg[1] & mask) != value)
    {
        msg[1] = (msg[1] & ~mask) | value;
        struct i2c_msg write = {.addr = RK628_I2C_ADDR, .flags = 0, .len = sizeof(msg), .buf = (uint8_t *)msg};
        xfer.msgs = &write;
        xfer.nmsgs = 1;
        ret = ioctl(i2c, I2C_RDWR, &xfer) < 0 ? -1 : 0;
    }
    int err = errno;
    close(i2c);
    errno = err;
    return ret;
}

static int rk628_set_hpd(bool high)
{
    return rk628_update_bits(RK628_HDMI_SETUP_CTRL, RK628_HOT_PLUG_DETECT, high ? RK628_HOT_PLUG_DETECT : 0);
}

static int write_edid_blocks(int fd, uint8_t *edid, size_t size)
{
    struct v4l2_edid v4l2_edid;
    memset(&v4l2_edid, 0, sizeof(v4l2_edid));
    v4l2_edid.blocks = size / 128;
    v4l2_edid.edid = edid;
    return ioctl(fd, VIDIOC_S_EDID, &v4l2_edid);
}

// Without a signal the driver raises HPD again and again to retry the receiver.
// Keep it low, in pulses too short for a source to notice, while the display is hidden.
static void *q1_hold_hpd_low(void *arg)
{
    (void)arg;
    for (;;)
    {
        pthread_mutex_lock(&q1_display_mutex);
        if (!q1_display_hidden)
        {
            q1_hpd_thread_running = false;
            pthread_mutex_unlock(&q1_display_mutex);
            return NULL;
        }
        rk628_set_hpd(false);
        pthread_mutex_unlock(&q1_display_mutex);
        usleep(Q1_HPD_POLL_MS * 1000);
    }
}

static int q1_hide_display(int fd)
{
    if (write_edid_blocks(fd, NULL, 0) < 0)
        return -1;
    return rk628_update_bits(RK628_GRF_SYSTEM_CON0, RK628_EDID_ADAPTER_MASK, RK628_EDID_ADAPTER_MASK);
}

// S_EDID restores the EDID address. On the RK628F it also leaves HPD low until the
// source cycles its 5 V supply, which many sources never do, so raise it here.
static int q1_show_display(int fd, uint8_t *edid, size_t size)
{
    if (write_edid_blocks(fd, edid, size) < 0)
        return -1;
    return rk628_set_hpd(true);
}

static int q1_set_edid(int fd, uint8_t *edid, size_t size)
{
    uint8_t previous[MAX_EDID_SIZE];
    int previous_size = 0;
    int ret;

    pthread_mutex_lock(&q1_display_mutex);
    if (size == 0)
    {
        ret = q1_hide_display(fd);
        if (ret == 0)
        {
            pthread_t thread;
            q1_display_hidden = true;
            if (!q1_hpd_thread_running && pthread_create(&thread, NULL, q1_hold_hpd_low, NULL) == 0)
            {
                q1_hpd_thread_running = true;
                pthread_detach(thread);
            }
        }
        pthread_mutex_unlock(&q1_display_mutex);
        return ret;
    }
    if (!q1_display_hidden)
    {
        // Take a visible display away long enough for the source to drop it.
        previous_size = get_edid(previous, sizeof(previous));
        ret = q1_hide_display(fd);
        for (int waited_ms = 0; ret == 0 && waited_ms < Q1_AWAY_MS; waited_ms += Q1_HPD_POLL_MS)
        {
            rk628_set_hpd(false);
            usleep(Q1_HPD_POLL_MS * 1000);
        }
    }
    q1_display_hidden = false;
    ret = q1_show_display(fd, edid, size);
    if (ret != 0 && previous_size > 0)
    {
        int err = errno;
        q1_show_display(fd, previous, (size_t)previous_size);
        errno = err;
    }
    pthread_mutex_unlock(&q1_display_mutex);
    return ret;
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

    int fd = open(V4L_SUBDEV, O_RDWR);
    if (fd < 0)
    {
        log_error("Failed to open device");
        return -1;
    }

    if (size > 0)
    {
        fix_edid_checksum(edid, size);
    }

    int ret = has_q1_capture_sku() ? q1_set_edid(fd, edid, size) : write_edid_blocks(fd, edid, size);
    if (ret < 0)
    {
        log_error("Failed to set EDID: %s", strerror(errno));
        close(fd);
        return -1;
    }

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
