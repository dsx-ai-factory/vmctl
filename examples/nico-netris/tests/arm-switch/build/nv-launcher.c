// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
int main(int argc,char **argv) {
 char **args=calloc((size_t)argc+2,sizeof(char*));
 if(!args){perror("calloc");return 1;}
 args[0]="/usr/bin/python3";args[1]="/usr/local/libexec/netris-nv-probe.py";
 for(int i=1;i<argc;i++)args[i+1]=argv[i];
 execv(args[0],args);perror("execv python3");free(args);return 1;
}
