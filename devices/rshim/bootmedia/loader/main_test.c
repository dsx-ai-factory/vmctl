// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
#include <assert.h>
#include <stdlib.h>
#include <string.h>
#include "main.c"

static u64 position,largest;
static status injected;
static int empty;
static status seek(file *f,u64 offset){(void)f;position=offset;return 0;}
static status read_chunk(file *f,u64 *size,void *data){
 (void)f;
 if(injected)return injected;
 if(empty){*size=0;return 0;}
 if(*size>(1ULL<<20))return 0x8000000000000004ULL;
 if(*size>largest)largest=*size;
 for(u64 i=0;i<*size;i++)((u8 *)data)[i]=(u8)((position+i)%251);
 position+=*size;return 0;
}
int main(void){
 file source={.read=read_chunk,.set_position=seek};initrd_file=&source;
 initrd_size=(3ULL<<20)+13;
 u8 end[]={0x7f,0xff,4,0};u64 size=0;
 assert(load_initrd(&initrd_protocol,end,0,&size,0)==too_small);
 assert(size==initrd_size);
 u8 *data=malloc((size_t)size+8);assert(data);memset(data,0xa5,(size_t)size+8);
 size--;
 assert(load_initrd(&initrd_protocol,end,0,&size,data)==too_small);
 assert(data[0]==0xa5);
 assert(load_initrd(&initrd_protocol,end,0,&size,data)==0);
 assert(size==initrd_size&&largest==(1ULL<<20));
 for(u64 i=0;i<size;i++)assert(data[i]==(u8)(i%251));
 for(u64 i=size;i<size+8;i++)assert(data[i]==0xa5);
 injected=0x800000000000000eULL;
 assert(load_initrd(&initrd_protocol,end,0,&size,data)==injected);
 injected=0;empty=1;
 assert(load_initrd(&initrd_protocol,end,0,&size,data)==io_error);
 assert(load_initrd(&initrd_protocol,end,1,&size,data)==invalid);
 assert(load_initrd(&initrd_protocol,end,0,0,data)==invalid);
 free(data);return 0;
}
