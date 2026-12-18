ARG CONTAINER_NGINX_IMAGE_REGISTRY
ARG TAG
ARG IMAGE_PATH
FROM ${CONTAINER_NGINX_IMAGE_REGISTRY}${IMAGE_PATH}:${TAG} AS install
LABEL maintainer="NGINX Docker Maintainers <docker-maint@nginx.com>"

ARG OS_RELEASE
ARG OS_VERSION
ARG PACKAGE_NAME

WORKDIR /agent
COPY ./build/${PACKAGE_NAME}.rpm /agent/build/${PACKAGE_NAME}.rpm
COPY ./ /agent

# Package scripts of the bundled agent rely on systemctl, which is not available in the container.
RUN if rpm -q nginx-agent; then rpm -e --noscripts nginx-agent; fi \
    && rpm -i /agent/build/${PACKAGE_NAME}.rpm \
    && rm /agent/build/${PACKAGE_NAME}.rpm

RUN unlink /var/log/nginx/access.log
RUN unlink /var/log/nginx/error.log
